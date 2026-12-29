package s3files

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/duckdb/duckdb-go/v2"
)

// localDuckDB is a DuckDB with dbpad's table macros and no extensions, reading files of this Mac.
func localDuckDB(t *testing.T) (*sql.DB, *duckdb.Connector) {
	t.Helper()
	connector, err := duckdb.NewConnector("", func(driver.ExecerContext) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	database := sql.OpenDB(connector)
	t.Cleanup(func() { _ = database.Close() })
	for _, setup := range []string{"SET autoinstall_known_extensions = false", "SET autoload_known_extensions = false"} {
		if _, err := database.Exec(setup); err != nil {
			t.Fatal(err)
		}
	}
	if err := createTableMacros(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	return database, connector
}

// table runs a statement and renders its column names and rows.
func table(database *sql.DB, statement string) (string, error) {
	rows, err := database.Query(statement)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	rendered := []string{strings.Join(columns, "|")}
	for rows.Next() {
		cells, targets := make([]any, len(columns)), make([]any, len(columns))
		for index := range cells {
			targets[index] = &cells[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return "", err
		}
		texts := make([]string, len(cells))
		for index, cell := range cells {
			texts[index] = fmt.Sprint(cell)
		}
		rendered = append(rendered, strings.Join(texts, "|"))
	}
	return strings.Join(rendered, "\n"), rows.Err()
}

func TestMacrosReadLocalFiles(t *testing.T) {
	database, _ := localDuckDB(t)
	folder := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(folder, name)
		writeFile(t, path, content)
		return quoteLiteral(path)
	}
	late := "id,value\n" + strings.Repeat("1,1\n", 30000) + "2,oops\n"
	lateKey := strings.Repeat("{\"id\":1,\"nest\":{\"a\":1}}\n", 30000)
	cases := []struct{ name, statement, want string }{
		{"uneven rows", "dbpad_csv_small(" + write("uneven.csv", "a,b,c\n1,2,3\n4,5\n6,7,8,9\n") + ")",
			"a|b|c|column3\n1|2|3|<nil>\n4|5|<nil>|<nil>\n6|7|8|9"},
		{"a quoted line break", "dbpad_csv(" + write("quoted.csv", "id,note\n1,\"one\ntwo\"\n2,plain\n") + ")", "id|note\n1|one\ntwo\n2|plain"},
		{"semicolons", "dbpad_csv(" + write("semi.csv", "id;name\n1;acme, inc\n2;bolt\n") + ")", "id|name\n1|acme, inc\n2|bolt"},
		{"commas inside TSV cells", "dbpad_tsv_small(" + write("commas.tsv", "name\tnote\nx, y\ta, b\np, q\tc, d\n") + ")", "name|note\nx, y|a, b\np, q|c, d"},
		{"uneven TSV", "dbpad_tsv(" + write("uneven.tsv", "a\tb\n1\t2\n3\n") + ")", "a|b\n1|2\n3|<nil>"},
		{"no header", "dbpad_csv_small(" + write("bare.csv", "1,acme\n2,bolt\n") + ")", "column0|column1\n1|acme\n2|bolt"},
		{"header only", "dbpad_csv_small(" + write("header.csv", "id,brand\n") + ")", "id|brand"},
		{"gzip", "dbpad_csv(" + write("packed.csv.gz", gzipped(t, "a,b\n1,2\n")) + ")", "a|b\n1|2"},
		{"zstd", "dbpad_csv(" + write("packed.CSV.ZST", zstandard(t, "a,b\n1,2\n")) + ")", "a|b\n1|2"},
		{"zstd json", "dbpad_json(" + write("packed.jsonl.zst", zstandard(t, "{\"a\":1}\n")) + ")", "a\n1"},
		{"a late non-number", "dbpad_csv_small(" + write("late.csv", late) + ") where id = 2", "id|value\n2|oops"},
		{"different columns", "dbpad_csv_small([" + write("first.csv", "id,brand\n1,acme\n") + "," + write("second.csv", "id,price\n2,3.5\n") + "]) order by id",
			"id|brand|price\n1|acme|<nil>\n2|<nil>|3.5"},
		{"json array", "dbpad_json(" + write("array.json", `[{"id":1},{"id":2}]`) + ")", "id\n1\n2"},
		{"json lines", "dbpad_json(" + write("lines.jsonl", "{\"id\":1}\n{\"id\":2,\"brand\":\"acme\"}\n") + ")", "id|brand\n1|<nil>\n2|acme"},
		{"one pretty object", "dbpad_json(" + write("pretty.json", "{\n  \"id\": 1,\n  \"name\": \"acme\"\n}\n") + ")", "id|name\n1|acme"},
		{"nested value", "dbpad_json(" + write("nested.json", `{"id":1,"nest":{"x":2},"tags":["a","b"]}`) + ")", "id|nest|tags\n1|map[x:2]|[a b]"},
		// left to guess, DuckDB takes these rows for comments and drops them
		{"rows that start with #", "dbpad_csv_small(" + write("hash.csv", "code,name\n#1001,acme\n1002,bolt\n# total,2\n") + ")",
			"code|name\n#1001|acme\n1002|bolt\n# total|2"},
		{"# rows in a large file", "dbpad_csv(" + write("hashlarge.csv", "code,name\n#1001,acme\n#1002,bolt\n1003,core\n") + ")",
			"code|name\n#1001|acme\n#1002|bolt\n1003|core"},
		{"# rows in a TSV", "dbpad_tsv(" + write("hash.tsv", "code\tname\n#1001\tacme\n1002\tbolt\n") + ")", "code|name\n#1001|acme\n1002|bolt"},
		{"a title line above the header", "dbpad_csv_small(" + write("title.csv", "Monthly report\nid,brand,price\n1,acme,2\n") + ")",
			"Monthly report|column1|column2\nid|brand|price\n1|acme|2"},
		// from a sample, DuckDB leaves these out without a word
		{"keys that come late, in the second file", "dbpad_json([" + write("early.jsonl", "{\"id\":1,\"nest\":{\"a\":1}}\n") + "," +
			write("later.jsonl", lateKey+"{\"id\":2,\"nest\":{\"a\":1,\"b\":2},\"added\":\"here\"}\n") + "]) where id = 2", "id|nest|added\n2|map[a:1 b:2]|here"},
	}
	for _, testCase := range cases {
		if got, err := table(database, "select * from "+testCase.statement); err != nil || got != testCase.want {
			t.Errorf("%s: %q, %v; want %q", testCase.name, got, err, testCase.want)
		}
	}
}

// The errors of real files, shortened; what each hint says to run has to work and keep every row.
func TestCSVErrorsAndTheirHints(t *testing.T) {
	database, _ := localDuckDB(t)
	folder := t.TempDir()
	numbers, words := "a,b\n"+strings.Repeat("1,2\n", 30000), "a,b\n"+strings.Repeat("1,x\n", 30000)
	cases := []struct {
		name, content, line, reason string
		hintRows                    int
	}{
		{"conversion.csv", numbers + "3\n4,oops\n", "Line: 4,oops", "Error when converting column \"b\"", 30002},
		{"columns.csv", numbers + "1,2,3,4\n", "Line: 1,2,3,4", "Expected Number of Columns: 2", 30002}, // raw lines: the header is one
		{"latin.csv", words + "3\n4,caf\xe9\n", "Line: 4,caf", "not utf-8 encoded", 30002},
	}
	for _, testCase := range cases {
		path := filepath.Join(folder, testCase.name)
		writeFile(t, path, testCase.content)
		_, err := table(database, "select * from dbpad_csv("+quoteLiteral(path)+")")
		short := csvError(err)
		if short == nil {
			t.Fatalf("%s: no error", testCase.name)
		}
		text := short.Error()
		for _, part := range []string{"CSV Error on Line: ", " of " + path, testCase.line, testCase.reason} {
			if !strings.Contains(text, part) {
				t.Errorf("%s: %q lacks %q", testCase.name, text, part)
			}
		}
		if len(text) > 900 || strings.Contains(text, "ignore_errors") || strings.Contains(text, "strict_mode") {
			t.Errorf("%s: not shortened: %q", testCase.name, text)
		}
		_, hint, found := strings.Cut(text, "console with `")
		if !found {
			t.Fatalf("%s: no hint in %q", testCase.name, text)
		}
		var rows int
		if err := database.QueryRow("select count(*) from " + strings.TrimSuffix(hint, "`.")).Scan(&rows); err != nil {
			t.Errorf("%s: the hint %q fails: %v", testCase.name, hint, err)
		}
		if rows != testCase.hintRows {
			t.Errorf("%s: the hint gives %d rows, want %d", testCase.name, rows, testCase.hintRows)
		}
	}
	other := errors.New("Binder Error: no such column")
	if csvError(other) != other || csvError(nil) != nil {
		t.Error("other errors are changed")
	}
}

func TestTSVErrorHintKeepsTheColumns(t *testing.T) {
	database, _ := localDuckDB(t)
	path := filepath.Join(t.TempDir(), "conversion.tsv")
	writeFile(t, path, "name\tcount\n"+strings.Repeat("x, y\t1\n", 30000)+"p, q\toops\n")
	_, err := table(database, "select * from dbpad_tsv("+quoteLiteral(path)+")")
	if err == nil {
		t.Fatal("no error")
	}
	_, hint, found := strings.Cut(csvError(err).Error(), "console with `")
	if !found {
		t.Fatalf("no hint in %q", csvError(err))
	}
	got, err := table(database, "select * from "+strings.TrimSuffix(hint, "`.")+" offset 30000")
	if err != nil || got != "name|count\np, q|oops" {
		t.Errorf("%q: %q, %v", hint, got, err)
	}
}

func TestSniffingErrorsAreShortened(t *testing.T) {
	long := errors.New("Invalid Input Error: Error when sniffing file \"s3://bucket/x.csv\".\nIt was not possible to automatically detect the CSV parsing dialect\n" +
		"The search space used was:\nDelimiter Candidates: ','\nPossible fixes:\n* Enable ignore errors (ignore_errors=true)")
	want := "Invalid Input Error: Error when sniffing file \"s3://bucket/x.csv\".\nIt was not possible to automatically detect the CSV parsing dialect"
	if got := csvError(long).Error(); got != want {
		t.Errorf("%q", got)
	}
}

// Unquoted names reach the macros through a replacement scan, with the file access lock of open already set.
func TestMacrosThroughAReplacementScan(t *testing.T) {
	database, connector := localDuckDB(t)
	folder := t.TempDir()
	first, second := filepath.Join(folder, "first.csv"), filepath.Join(folder, "second.csv")
	writeFile(t, first, "id\n1\n")
	writeFile(t, second, "id\n2\n")
	duckdb.RegisterReplacementScan(connector, func(string) (string, []any, error) {
		return "dbpad_csv_small", []any{[]string{first, second}}, nil
	})
	// the scan is registered for new connections
	database.SetMaxIdleConns(0)
	for _, lock := range []string{"SET allowed_directories = [" + quoteLiteral(folder+"/") + "]", "SET enable_external_access = false"} {
		if _, err := database.Exec(lock); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := table(database, "select * from sales order by 1"); err != nil || got != "id\n1\n2" {
		t.Errorf("%q, %v", got, err)
	}
}
