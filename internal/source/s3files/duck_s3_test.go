package s3files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dbpad/internal/core"
)

func TestDuckDBOverS3TextFiles(t *testing.T) {
	source, fake := openOffline(t, "", map[string]string{
		"x.csv":                          "id,brand\n1,acme\n4,bolt\n5,bolt\n6,core\n",
		"packed.csv.gz":                  gzipped(t, "id,brand\n1,acme\n2,bolt\n"),
		"events.jsonl":                   "{\"id\":1}\n{\"id\":2,\"brand\":\"acme\"}\n",
		"daily/dt=2026-01-01/part-0.csv": "id,brand\n1,acme\n",
		"daily/dt=2026-01-02/part-0.csv": "id,brand,price\n2,bolt,3.5\n",
		"tabbed.tsv":                     "name\tnote\nx, y\ta, b\n",
		"bad.csv":                        "a\n" + strings.Repeat("1\n", 30000) + "1,2,3\n",
	})
	startDuckDB(t, source)
	cases := []struct{ statement, want string }{
		{`select * from "x.csv" order by id limit 2`, "[[1 acme] [4 bolt]]"},
		{`select * from "packed.csv.gz" order by id`, "[[1 acme] [2 bolt]]"},
		{`select id, brand, price, dt from "daily" order by id`, "[[1 acme <nil> 2026-01-01] [2 bolt 3.5 2026-01-02]]"},
		{`select * from "events.jsonl" order by id`, "[[1 <nil>] [2 acme]]"},
		{`select * from "tabbed.tsv"`, "[[x, y a, b]]"},
		// an unquoted name goes through the replacement scan
		{`select count(*) from daily`, "[[2]]"},
		// the filters the grid writes
		{"SELECT * FROM (\nSELECT * FROM \"x.csv\"\n) AS dbpad_result\nWHERE \"brand\"::text ILIKE '%OLT%'\nORDER BY 1 DESC", "[[5 bolt] [4 bolt]]"},
		{`select count(*) from read_csv('s3://bucket/backups/x.csv', all_varchar=true)`, "[[4]]"},
	}
	for _, testCase := range cases {
		if sink, _ := query(t, source, testCase.statement, 100); fmt.Sprint(sink.rows) != testCase.want {
			t.Errorf("%s: %v, want %s", testCase.statement, sink.rows, testCase.want)
		}
	}
	description, err := source.DescribeFiles(context.Background(), "x.csv")
	if err != nil {
		t.Fatal(err)
	}
	if description.Files != 1 || len(description.Columns) != 2 || description.Columns[0].Name != "id" || description.Columns[0].Type != "BIGINT" {
		t.Errorf("describe: %+v", description)
	}
	session, _ := source.OpenSession(context.Background())
	_, err = session.Query(context.Background(), core.QueryRequest{QueryID: "q", SQL: `select * from "bad.csv" where a = 0`, RowCap: 10}, &collected{})
	if err == nil || !strings.Contains(err.Error(), "of s3://bucket/backups/bad.csv") || !strings.Contains(err.Error(), "raw lines") {
		t.Errorf("a bad line: %v", err)
	}
	if fake.requests.Load() == 0 {
		t.Error("nothing was read from the bucket")
	}
}

// The first page of a large CSV must not read the whole file.
func TestDuckDBOverS3FirstPageOfALargeCSV(t *testing.T) {
	source, fake := openOffline(t, "", nil)
	path := filepath.Join(fake.root, "backups", "big.csv")
	var content strings.Builder
	content.WriteString("id,brand,note\n")
	for index := 0; content.Len() < 40<<20; index++ {
		fmt.Fprintf(&content, "%d,acme,%s\n", index, strings.Repeat("n", 80))
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	startDuckDB(t, source)
	before := fake.served.Load()
	sink, summary := query(t, source, `select * from "big.csv"`, 500)
	served := fake.served.Load() - before
	t.Logf("the first page of a %d byte CSV: %d bytes served", content.Len(), served)
	if len(sink.rows) != 500 || !summary.Truncated {
		t.Errorf("%d rows, truncated %v", len(sink.rows), summary.Truncated)
	}
	if served >= 20<<20 {
		t.Errorf("%d bytes served, want under 20 MB", served)
	}
}

// JSON is typed from all of its data, so its first page reads all of it; this logs what that costs.
func TestDuckDBOverS3FirstPageOfALargeJSON(t *testing.T) {
	source, fake := openOffline(t, "", nil)
	var content strings.Builder
	for index := 0; content.Len() < 40<<20; index++ {
		fmt.Fprintf(&content, "{\"id\":%d,\"brand\":\"acme\",\"note\":\"%s\"}\n", index, strings.Repeat("n", 80))
	}
	writeFile(t, filepath.Join(fake.root, "backups", "big.jsonl"), content.String())
	startDuckDB(t, source)
	before := fake.served.Load()
	sink, _ := query(t, source, `select * from "big.jsonl"`, 500)
	t.Logf("the first page of a %d byte JSON lines file: %d bytes served", content.Len(), fake.served.Load()-before)
	if len(sink.rows) != 500 {
		t.Errorf("%d rows", len(sink.rows))
	}
}

// A large CSV is typed from its first rows; a later value that does not fit must neither be rounded nor fail.
func TestDuckDBOverS3LateValuesInALargeCSV(t *testing.T) {
	filler := strings.Repeat("7,3,some text that makes the file large enough to be sampled\n", smallTableBytes/60+20000)
	dated := func(day string) string { return strings.ReplaceAll(filler, "7,3,", "7,"+day+",") }
	files := map[string]string{
		"late/fraction.csv":           "id,price,note\n" + filler + "8,1.5,late\n",
		"late/text.csv":               "id,price,note\n" + filler + "8,n/a,late\n",
		"late/year=2026/fraction.csv": "id,price,note\n" + filler + "8,2.5,late\n",
		"late/time.csv":               "id,day,note\n" + dated("2026-01-01") + "8,2026-01-02 10:30:00,late\n",
		"late/slash.csv":              "id,day,note\n" + dated("25/01/2026") + "8,26/01/2026 10:30:00,late\n",
		"days.csv":                    "id,day,note\n" + dated("25/01/2026") + "8,26/01/2026,late\n",
		"plain.csv":                   "id,price,note\n" + filler + "8,12,late\n",
	}
	source, _ := openOffline(t, "", files)
	startDuckDB(t, source)
	for statement, want := range map[string]string{
		`select price from "late/fraction.csv" where note = 'late'`:                 "[[1.5]]",
		`select day from "late/time.csv" where note = 'late'`:                       "[[2026-01-02 10:30:00]]",
		`select day from "late/slash.csv" where note = 'late'`:                      "[[26/01/2026 10:30:00]]",
		`select day, typeof(day) from "days.csv" where id = 8`:                      "[[2026-01-26 DATE]]",
		`select id, price from "late/text.csv" where note = 'late'`:                 "[[8 n/a]]",
		`select price, year from "late/year=2026/fraction.csv" where id = 8`:        "[[2.5 2026]]",
		`select id, price, typeof(price) from "plain.csv" order by id desc limit 1`: "[[8 12 BIGINT]]",
	} {
		if sink, _ := query(t, source, statement, 10); fmt.Sprint(sink.rows) != want {
			t.Errorf("%s: %v, want %s", statement, sink.rows, want)
		}
	}
	if sink, _ := query(t, source, `select id, price from "late/fraction.csv"`, 1); fmt.Sprint(sink.rows) != "[[7 3]]" {
		t.Errorf("first row: %v", sink.rows)
	}
}

func TestDuckDBOverS3LateFractionInAFolder(t *testing.T) {
	filler := strings.Repeat("7,3,some text that makes the file large enough to be sampled\n", smallTableBytes/60+20000)
	source, _ := openOffline(t, "", map[string]string{"sheets/part.csv": "id,price,note\n" + filler + "8,1.5,late\n"})
	startDuckDB(t, source)
	for range 2 { // the second time the types are known
		if sink, _ := query(t, source, `select price from sheets where note = 'late'`, 10); fmt.Sprint(sink.rows) != "[[1.5]]" {
			t.Errorf("late fraction through a bare folder name: %v", sink.rows)
		}
	}
	columns, err := source.DescribeFiles(context.Background(), "sheets")
	if err != nil || columns.Columns[1].Type != "DOUBLE" {
		t.Errorf("columns after the late fraction: %+v, %v", columns, err)
	}
}
