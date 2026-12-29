package s3files

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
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
	// served counts the bytes of file content sent.
	served atomic.Int64
	// classes are the storage classes of the keys that are not in the standard one.
	classes map[string]string
	// aliases are extra keys served from another key's file (names a disk cannot hold, such as one starting with "/").
	aliases map[string]string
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
	StorageClass string `xml:",omitempty"`
}
type listPrefix struct{ Prefix string }

func (fake *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fake.requests.Add(1)
	_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.URL.Query().Get("list-type") == "2" {
		fake.list(w, r)
		return
	}
	if actual, isAlias := fake.aliases[key]; isAlias {
		key = actual
	}
	file, err := os.Open(filepath.Join(fake.root, filepath.FromSlash(key)))
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>no such key</Message></Error>`)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	size := info.Size()
	w.Header().Set("ETag", `"v1"`)
	if class := fake.classes[key]; class != "" {
		w.Header().Set("x-amz-storage-class", class)
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		return
	}
	var from, to int64
	if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to); err == nil {
		// as S3: no byte of the range is in the object (any range of an empty one)
		if from >= size {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			fmt.Fprint(w, `<Error><Code>InvalidRange</Code><Message>range not satisfiable</Message></Error>`)
			return
		}
		to = min(to, size-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, size))
		w.Header().Set("Content-Length", strconv.FormatInt(to-from+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		sent, _ := io.Copy(w, io.NewSectionReader(file, from, to-from+1))
		fake.served.Add(sent)
		return
	}
	sent, _ := io.Copy(w, file)
	fake.served.Add(sent)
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
	for alias := range fake.aliases {
		keys = append(keys, alias)
	}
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
		actual := key
		if target, isAlias := fake.aliases[key]; isAlias {
			actual = target
		}
		info, _ := os.Stat(filepath.Join(fake.root, filepath.FromSlash(actual)))
		result.Contents = append(result.Contents, listObject{Key: key, LastModified: "2026-01-01T00:00:00.000Z", ETag: `"v1"`, Size: info.Size(), StorageClass: fake.classes[actual]})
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

// openOffline opens a source over the fake without starting DuckDB; its bucket folder "backups" holds what is in files.
func openOffline(t *testing.T, engine string, files map[string]string) (*Source, *fakeS3) {
	t.Helper()
	fake := &fakeS3{root: t.TempDir(), aliases: map[string]string{}, classes: map[string]string{}}
	for name, content := range files {
		writeFile(t, filepath.Join(fake.root, "backups", filepath.FromSlash(name)), content)
	}
	if err := os.MkdirAll(filepath.Join(fake.root, "backups"), 0o755); err != nil {
		t.Fatal(err)
	}
	return openServed(t, engine, fake), fake
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openFake(t *testing.T, engine string) (*Source, *fakeS3) {
	t.Helper()
	fake := &fakeS3{root: t.TempDir(), aliases: map[string]string{"backups//odd.parquet": "backups/one.parquet"}}
	writeSales(t, filepath.Join(fake.root, "backups", "sales", "dt=2026-01-01", "part-0.parquet"), 0, 2500)
	writeSales(t, filepath.Join(fake.root, "backups", "sales", "dt=2026-01-02", "part-0.parquet"), 2500, 2500)
	writeSales(t, filepath.Join(fake.root, "backups", "one.parquet"), 0, 10)
	if err := os.WriteFile(filepath.Join(fake.root, "backups", "sales", "_SUCCESS"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	source := openServed(t, engine, fake)
	startDuckDB(t, source)
	return source, fake
}

func openServed(t *testing.T, engine string, fake *fakeS3) *Source {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	host, portText, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	opened, err := Open(context.Background(), core.Profile{Kind: core.KindS3, Host: host, Port: port, Database: "bucket/backups", User: "key", Region: "us-east-1", Engine: engine}, "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	return opened.(*Source)
}

func startDuckDB(t *testing.T, source *Source) {
	t.Helper()
	if duck, isDuck := source.engine.(*duckEngine); isDuck {
		_, done, err := duck.use(context.Background())
		if err != nil && os.Getenv("DBPAD_SKIP_DUCKDB_TESTS") != "" {
			t.Skipf("DuckDB's S3 extension is not available here: %v", err)
		}
		if err != nil {
			t.Fatalf("DuckDB could not start (set DBPAD_SKIP_DUCKDB_TESTS=1 to skip its tests without internet): %v", err)
		}
		done()
	}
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
	if got := fmt.Sprint(page.Entries); !strings.Contains(got, "{sales sales/ true") || !strings.Contains(got, "{/ / true") || !strings.Contains(got, "{one.parquet one.parquet false") {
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
	// keys that start with "/" (a folder with an empty name)
	if odd, err := source.ListFiles(context.Background(), "/", ""); err != nil || len(odd.Entries) != 1 || odd.Entries[0].Path != "/odd.parquet" {
		t.Errorf("the / folder: %+v, %v", odd.Entries, err)
	}
	for _, name := range []string{`"/odd.parquet"`, `"/"`, `"sales/"`} {
		want := "[[10]]"
		if name == `"sales/"` {
			want = "[[5000]]"
		}
		if sink, _ = query(t, source, `select count(*) from `+name, 1000); fmt.Sprint(sink.rows) != want {
			t.Errorf("count of %s: %v, want %s", name, sink.rows, want)
		}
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
			`select * from nothing`:            "no table files",
			`drop table sales`:                 "read-only",
			`select nope from "one.parquet"`:   "columns here: id, brand, price",
			`select * from "sales" where id =`: "ends too early",
		},
		"": {
			`select * from nothing`:                                          "no table files",
			`drop table sales`:                                               "read-only",
			`copy (select 1) to 's3://bucket/backups/x.csv'`:                 "read-only",
			`explain analyze copy (select 1) to 's3://bucket/backups/x.csv'`: "read-only",
			`select 1; select 2`:                                             "one statement",
			`select * from read_csv('/etc/hosts')`:                           "disabled",
		},
	}
	for engine, statements := range cases {
		t.Run("engine="+engine, func(t *testing.T) {
			source, _ := openFake(t, engine)
			session, _ := source.OpenSession(context.Background())
			for statement, want := range statements {
				_, err := session.Query(context.Background(), core.QueryRequest{QueryID: "q", SQL: statement, RowCap: 10}, &collected{})
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s: got %v, want an error containing %q", statement, err, want)
				}
			}
		})
	}
}

func TestSecretFollowsNewCredentials(t *testing.T) {
	source, _ := openFake(t, "")
	duck := source.engine.(*duckEngine)
	duck.mutex.Lock()
	duck.secretFor = "an older key" // as if the AWS login had been renewed since
	duck.mutex.Unlock()
	if sink, _ := query(t, source, `select count(*) from sales`, 10); fmt.Sprint(sink.rows) != "[[5000]]" {
		t.Errorf("after new credentials: %v", sink.rows)
	}
}
