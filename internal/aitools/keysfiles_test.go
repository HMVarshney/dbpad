package aitools

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"dbpad/internal/core"
	redissource "dbpad/internal/source/redis"
	"dbpad/internal/source/s3files"
)

func historyStatements(t *testing.T, current fixture) string {
	t.Helper()
	var statements []string
	for _, entry := range current.entries(t) {
		if entry.Origin != "ai" {
			t.Errorf("not marked as AI: %+v", entry)
		}
		statements = append(statements, entry.Statement)
	}
	return strings.Join(statements, "\n")
}

func TestRedis(t *testing.T) {
	server := miniredis.RunT(t)
	server.RequireUserAuth("reader", "reader-secret")
	current := newFixture(t, fmt.Sprintf("profiles:\n  - {id: cache, name: Cache, kind: redis, host: 127.0.0.1, port: %s, user: owner, prod: true, read_only_user: reader}\n", server.Port()),
		map[core.Kind]core.Opener{core.KindRedis: redissource.Open})
	current.passwords[core.ReadOnlyUserSecretID("cache")] = "reader-secret"
	ctx := context.Background()
	if _, err := current.service.Keys(ctx, KeysInput{Connection: "Cache"}); err != ErrAccessOff {
		t.Fatalf("before opting in: %v", err)
	}
	current.allow(t, "cache", true)
	longJSON := `{"items":"` + strings.Repeat("x", 30_000) + `"}`
	server.Set("user:1", longJSON)
	server.HSet("user:2", "name", "example", "note", strings.Repeat("y", 5000))
	for index := range 250 {
		_, _ = server.Push("queue", fmt.Sprintf("job-%d", index))
	}
	server.DB(3).Set("elsewhere", "three")

	keys, err := current.service.Keys(ctx, KeysInput{Connection: "Cache", Match: "user:*"})
	if err != nil || len(keys.Rows) != 2 || keys.Next != "" || keys.Connection != "Cache" {
		t.Fatalf("keys: %+v %v", keys, err)
	}
	text, err := current.service.ReadKey(ctx, KeyInput{Connection: "Cache", Key: "user:1"})
	if err != nil || text.Rows[0][0] != longJSON || text.Incomplete != "" || text.Type != "string" {
		t.Errorf("a long string is not whole: %s %v", text.Incomplete, err)
	}
	if field, err := current.service.ReadKey(ctx, KeyInput{Connection: "Cache", Key: "user:2"}); err != nil || len(field.Rows) != 2 {
		t.Errorf("hash: %+v %v", field, err)
	}
	var jobs []string
	for cursor, pages := "", 0; pages == 0 || cursor != ""; pages++ {
		page, err := current.service.ReadKey(ctx, KeyInput{Connection: "Cache", Key: "queue", Cursor: cursor})
		if err != nil || page.Length != 250 {
			t.Fatalf("list: %+v %v", page, err)
		}
		for _, row := range page.Rows {
			jobs = append(jobs, row[1].(string))
		}
		cursor = page.Next
	}
	if len(jobs) != 250 || jobs[249] != "job-249" {
		t.Errorf("%d list entries", len(jobs))
	}
	if other, err := current.service.ReadKey(ctx, KeyInput{Connection: "Cache", Database: "3", Key: "elsewhere"}); err != nil || other.Rows[0][0] != "three" || other.Database != "3" {
		t.Errorf("database 3: %+v %v", other, err)
	}
	if _, err := current.service.ReadKey(ctx, KeyInput{Connection: "Cache", Key: "missing"}); err == nil {
		t.Error("a missing key was read")
	}
	for name, call := range map[string]func() error{
		"run_query": func() error {
			_, err := current.service.Query(ctx, QueryInput{Connection: "Cache", SQL: "FLUSHALL"})
			return err
		},
		"list_tables": func() error { _, err := current.service.Tables(ctx, TablesInput{Connection: "Cache"}); return err },
		"list_files":  func() error { _, err := current.service.Files(ctx, FilesInput{Connection: "Cache"}); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "use list_databases, list_keys and read_key") {
			t.Errorf("%s: %v", name, err)
		}
	}
	statements := historyStatements(t, current)
	for _, wanted := range []string{`SCAN 0 MATCH "user:*" COUNT 500`, `GET "user:1"`, `HSCAN "user:2" 0 COUNT 100`, `LRANGE "queue" 200 299`, `TYPE "missing"`} {
		if !strings.Contains(statements, wanted) {
			t.Errorf("history lacks %s:\n%s", wanted, statements)
		}
	}
	current.writeProfiles(t, fmt.Sprintf("profiles:\n  - {id: cache, name: Cache, kind: redis, host: 127.0.0.1, port: %s, user: owner, prod: true}\n", server.Port()))
	if _, err := current.service.Keys(ctx, KeysInput{Connection: "Cache"}); err == nil || !strings.Contains(err.Error(), "needs a read-only user") {
		t.Errorf("production without a read-only user: %v", err)
	}
}

func TestPagesThatDoNotFitAreNotContinued(t *testing.T) {
	service := New(Config{MaxResultBytes: 40})
	rows := [][]any{{"aaaaaaaaaa"}, {"bbbbbbbbbb"}, {"cccccccccc"}, {"dddddddddd"}}
	page, err := service.page([]core.Column{{Name: "key"}}, rows, "77", "use a narrower match")
	if err != nil || page.Next != "" || len(page.Rows) == len(rows) || !strings.Contains(page.Incomplete, "narrower match") {
		t.Errorf("%+v %v", page, err)
	}
	if page, _ = service.page(nil, rows[:1], "77", ""); page.Next != "77" || page.Incomplete == "" {
		t.Errorf("a page that fits: %+v", page)
	}
}

// bucketOf serves objects of one bucket to one access key.
func bucketOf(accessKey string, objects map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential="+accessKey+"/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if r.URL.Query().Get("list-type") != "2" {
			content, found := objects[key]
			if !found {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
			return
		}
		type object struct {
			Key  string
			Size int
		}
		listed := struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []object
		}{}
		for name, content := range objects {
			if strings.HasPrefix(name, r.URL.Query().Get("prefix")) {
				listed.Contents = append(listed.Contents, object{name, len(content)})
			}
		}
		slices.SortFunc(listed.Contents, func(first, second object) int { return strings.Compare(first.Key, second.Key) })
		_ = xml.NewEncoder(w).Encode(listed)
	}
}

func TestS3(t *testing.T) {
	server := httptest.NewServer(bucketOf("READERKEY", map[string]string{"exports/orders.csv": "id,total\n1,10\n2,32\n", "exports/run.log": "started\nfinished", "private.csv": "id\n1\n"}))
	t.Cleanup(server.Close)
	_, port, _ := strings.Cut(strings.TrimPrefix(server.URL, "http://"), ":")
	current := newFixture(t, fmt.Sprintf("profiles:\n  - {id: files, name: Files, kind: s3, host: 127.0.0.1, port: %s, database: example/exports, region: us-east-1, aws_profile: missing-profile, prod: true, read_only_user: READERKEY}\n", port),
		map[core.Kind]core.Opener{core.KindS3: s3files.OpenConfined})
	current.passwords[core.ReadOnlyUserSecretID("files")] = "reader-secret"
	current.allow(t, "files", true)
	ctx := context.Background()
	files, err := current.service.Files(ctx, FilesInput{Connection: "Files"})
	if err != nil || len(files.Rows) != 2 || files.Rows[0][0] != "orders.csv" || files.Rows[0][3] != true || files.Rows[1][3] != false {
		t.Fatalf("files: %+v %v", files, err)
	}
	logFile, err := current.service.ReadFile(ctx, FileInput{Connection: "Files", Path: "run.log"})
	if err != nil || logFile.Text != "started\nfinished" || logFile.Incomplete != "" {
		t.Errorf("log: %+v %v", logFile, err)
	}
	if _, err := current.service.ReadKey(ctx, KeyInput{Connection: "Files", Key: "x"}); err == nil || !strings.Contains(err.Error(), "use list_files") {
		t.Errorf("read_key: %v", err)
	}
	if !strings.Contains(historyStatements(t, current), `-- read the file "run.log"`) {
		t.Error("the file is not in the history")
	}
	total, err := current.service.Query(ctx, QueryInput{Connection: "Files", Database: "ignored", SQL: `select sum(total)::int from "orders.csv"`})
	if err != nil && os.Getenv("DBPAD_SKIP_DUCKDB_TESTS") != "" {
		t.Skipf("DuckDB is not available here: %v", err)
	}
	if err != nil || fmt.Sprint(total.Rows) != "[[42]]" {
		t.Errorf("query: %+v %v", total, err)
	}
	if described, err := current.service.DescribeFile(ctx, FileInput{Connection: "Files", Path: "orders.csv"}); err != nil || len(described.Columns) != 2 {
		t.Errorf("describe: %+v %v", described, err)
	}
	if _, err := current.service.Query(ctx, QueryInput{Connection: "Files", SQL: `select * from "s3://example/private.csv"`}); err == nil {
		t.Error("read a file outside the connection's folder")
	}
}
