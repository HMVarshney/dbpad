package s3files

import (
	"context"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/parquet-go/parquet-go"

	"dbpad/internal/core"
)

// fakeS3 serves a local folder as one bucket, the way S3 answers the three calls dbpad makes.
type fakeS3 struct {
	root     string
	requests atomic.Int64
}

type listResult struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool
	NextContinuationToken string `xml:",omitempty"`
	Contents              []listObject
	CommonPrefixes        []listPrefix
}
type listObject struct {
	Key          string
	LastModified string
	ETag         string
	Size         int64
}
type listPrefix struct{ Prefix string }

func (fake *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fake.requests.Add(1)
	_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.URL.Query().Get("list-type") == "2" {
		fake.list(w, r)
		return
	}
	content, err := os.ReadFile(filepath.Join(fake.root, filepath.FromSlash(key)))
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>no such key</Message></Error>`)
		return
	}
	w.Header().Set("ETag", `"v1"`)
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		return
	}
	var from, to int
	if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to); err == nil {
		to = min(to, len(content)-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(content)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(content[from : to+1])
		return
	}
	_, _ = w.Write(content)
}

func (fake *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	prefix, delimiter := r.URL.Query().Get("prefix"), r.URL.Query().Get("delimiter")
	var keys []string
	_ = filepath.Walk(fake.root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			key, _ := filepath.Rel(fake.root, path)
			keys = append(keys, filepath.ToSlash(key))
		}
		return nil
	})
	sort.Strings(keys)
	result := listResult{}
	seen := map[string]bool{}
	for _, key := range keys {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if rest := key[len(prefix):]; delimiter != "" && strings.Contains(rest, delimiter) {
			if folder := prefix + rest[:strings.Index(rest, delimiter)+1]; !seen[folder] {
				seen[folder] = true
				result.CommonPrefixes = append(result.CommonPrefixes, listPrefix{folder})
			}
			continue
		}
		info, _ := os.Stat(filepath.Join(fake.root, filepath.FromSlash(key)))
		result.Contents = append(result.Contents, listObject{Key: key, LastModified: "2026-01-01T00:00:00.000Z", ETag: `"v1"`, Size: info.Size()})
	}
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(result)
}

type sale struct {
	ID    int64   `parquet:"id"`
	Brand string  `parquet:"brand,dict"`
	Price float64 `parquet:"price"`
}

func writeSales(t *testing.T, path string, from, count int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	rows := make([]sale, count)
	for index := range rows {
		rows[index] = sale{ID: int64(from + index), Brand: []string{"acme", "bolt", "core"}[(from+index)%3], Price: float64(from+index) / 2}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := parquet.NewGenericWriter[sale](file, parquet.MaxRowsPerRowGroup(1000))
	if _, err := writer.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

type collected struct {
	columns []core.Column
	rows    [][]any
}

func (sink *collected) Columns(columns []core.Column) error { sink.columns = columns; return nil }
func (sink *collected) Rows(rows [][]any) error             { sink.rows = append(sink.rows, rows...); return nil }

func openFake(t *testing.T, engine string) (*Source, *fakeS3) {
	t.Helper()
	fake := &fakeS3{root: t.TempDir()}
	writeSales(t, filepath.Join(fake.root, "backups", "sales", "dt=2026-01-01", "part-0.parquet"), 0, 2500)
	writeSales(t, filepath.Join(fake.root, "backups", "sales", "dt=2026-01-02", "part-0.parquet"), 2500, 2500)
	writeSales(t, filepath.Join(fake.root, "backups", "one.parquet"), 0, 10)
	if err := os.WriteFile(filepath.Join(fake.root, "backups", "sales", "_SUCCESS"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	host, portText, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	opened, err := Open(context.Background(), core.Profile{Kind: core.KindS3, Host: host, Port: port, Database: "bucket/backups", User: "key", Region: "us-east-1", Engine: engine}, "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	source := opened.(*Source)
	if duck, isDuck := source.engine.(*duckEngine); isDuck {
		_, done, err := duck.use(context.Background())
		if err != nil {
			t.Skipf("DuckDB's S3 extension is not available here: %v", err)
		}
		done()
	}
	return source, fake
}

func query(t *testing.T, source *Source, statement string, rowCap int) (*collected, core.QuerySummary) {
	t.Helper()
	session, _ := source.OpenSession(context.Background())
	sink := &collected{}
	summary, err := session.Query(context.Background(), core.QueryRequest{QueryID: "q", SQL: statement, RowCap: rowCap}, sink)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return sink, summary
}

func TestBrowseAndQuery(t *testing.T) {
	for _, engine := range []string{"", core.EngineExperimental} {
		t.Run("engine="+engine, func(t *testing.T) { browseAndQuery(t, engine) })
	}
}

func browseAndQuery(t *testing.T, engine string) {
	source, fake := openFake(t, engine)
	page, err := source.ListFiles(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(page.Entries); !strings.Contains(got, "{sales sales true") || !strings.Contains(got, "{one.parquet one.parquet false") {
		t.Errorf("root listing: %v", got)
	}
	description, err := source.DescribeFiles(context.Background(), "sales")
	if err != nil {
		t.Fatal(err)
	}
	if description.Files != 2 || len(description.Columns) != 4 || description.Columns[3].Name != "dt" {
		t.Errorf("describe: %+v", description)
	}

	sink, summary := query(t, source, `select * from "sales"`, 100)
	if len(sink.rows) != 100 || !summary.Truncated || fmt.Sprint(sink.rows[0]) != "[0 acme 0 2026-01-01]" {
		t.Errorf("preview: %d rows, truncated %v, first %v", len(sink.rows), summary.Truncated, sink.rows[0])
	}
	sink, _ = query(t, source, `select dt, brand, count(*), max(price) from sales where brand <> 'core' group by dt, brand order by 1, 2`, 1000)
	if got := fmt.Sprint(sink.rows); got != "[[2026-01-01 acme 834 1249.5] [2026-01-01 bolt 833 1248.5] [2026-01-02 acme 833 2499] [2026-01-02 bolt 834 2499.5]]" {
		t.Errorf("grouped: %v", got)
	}
	sink, _ = query(t, source, `select count(*) from "sales/dt=2026-01-02/part-0.parquet" where id >= 4990`, 1000)
	if fmt.Sprint(sink.rows) != "[[10]]" {
		t.Errorf("one file: %v", sink.rows)
	}
	sink, _ = query(t, source, `select count(*) from 'sales/*/part-*.parquet'`, 1000)
	if fmt.Sprint(sink.rows) != "[[5000]]" {
		t.Errorf("pattern: %v", sink.rows)
	}
	// the filters the grid writes
	sink, _ = query(t, source, "SELECT * FROM (\nSELECT * FROM \"sales\"\n) AS dbpad_result\nWHERE \"brand\"::text ILIKE '%OLT%' AND \"id\" IN (1, 4, 5)\nORDER BY 1 DESC", 1000)
	if got := fmt.Sprint(sink.rows); got != "[[4 bolt 2 2026-01-01] [1 bolt 0.5 2026-01-01]]" {
		t.Errorf("grid filter: %v", got)
	}

	if engine != core.EngineExperimental {
		return
	}
	// dbpad's own engine: a second query on the same folder does not list it or open its files again
	before := fake.requests.Load()
	query(t, source, `select count(*) from sales`, 1000)
	if made := fake.requests.Load() - before; made != 0 {
		t.Errorf("a repeated count made %d requests, want 0", made)
	}
	source.RefreshFiles()
	query(t, source, `select count(*) from sales`, 1000)
	if fake.requests.Load() == before {
		t.Error("after a refresh the folder was not read again")
	}
}

func TestErrorsSayWhatToDo(t *testing.T) {
	cases := map[string]map[string]string{
		core.EngineExperimental: {
			`select * from nothing`:            "no Parquet files",
			`drop table sales`:                 "read-only",
			`select nope from "one.parquet"`:   "columns here: id, brand, price",
			`select * from "sales" where id =`: "ends too early",
		},
		"": {
			`select * from nothing`:                                          "no Parquet files",
			`drop table sales`:                                               "read-only",
			`copy (select 1) to 's3://bucket/backups/x.csv'`:                 "read-only",
			`explain analyze copy (select 1) to 's3://bucket/backups/x.csv'`: "read-only",
			`select 1; select 2`:                                             "one statement",
			`select * from read_csv('/etc/hosts')`:                           "disabled",
		},
	}
	for engine, statements := range cases {
		source, _ := openFake(t, engine)
		session, _ := source.OpenSession(context.Background())
		for statement, want := range statements {
			_, err := session.Query(context.Background(), core.QueryRequest{QueryID: "q", SQL: statement, RowCap: 10}, &collected{})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("engine %q: %s: got %v, want an error containing %q", engine, statement, err, want)
			}
		}
	}
}
