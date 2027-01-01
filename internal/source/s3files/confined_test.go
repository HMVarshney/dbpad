package s3files

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dbpad/internal/core"
)

func guardedQuery(source *Source, statement string, guard core.QueryGuard) (*collected, error) {
	session, _ := source.OpenSession(context.Background())
	sink := &collected{}
	_, err := session.Query(context.Background(), core.QueryRequest{QueryID: "q", SQL: statement, RowCap: 100, Guard: &guard}, sink)
	return sink, err
}

// An AI tool gets a login that may reach much more than the connection's folder.
func TestConfinedSourceStaysInItsFolder(t *testing.T) {
	source, fake := openOffline(t, "", map[string]string{"inside.csv": "id,word\n1,visible\n", "deep/more.csv": "id,word\n2,visible\n", "note.txt": "visible"})
	source.confined = true
	for _, outside := range []string{"backups-private/secret.csv", "secret.csv", "other/secret.csv"} {
		writeFile(t, filepath.Join(fake.root, filepath.FromSlash(outside)), "id,word\n1,topsecret\n")
	}
	startDuckDB(t, source)
	guard := core.QueryGuard{Timeout: 20 * time.Second}
	for _, statement := range []string{
		`select word from "inside.csv"`, `select word from deep`, `select word from "*.csv"`, `select word from "s3://bucket/backups/inside.csv"`,
		`select word from read_csv('s3://bucket/backups/inside.csv')`,
	} {
		if sink, err := guardedQuery(source, statement, guard); err != nil || len(sink.rows) != 1 || sink.rows[0][0] != "visible" {
			t.Errorf("%s: %v %v", statement, sink.rows, err)
		}
	}
	endpoint := "http://" + source.endpoint
	for _, statement := range []string{
		`select * from "s3://bucket/secret.csv"`, `select * from "s3://bucket/backups-private/secret.csv"`, `select * from "s3://bucket/backups-private"`,
		`select * from "s3://bucket/back*/secret.csv"`, `select * from "s3://another/backups/inside.csv"`, `select * from "../secret.csv"`,
		`select * from "s3://bucket/backups/../secret.csv"`, `select * from "s3://bucket"`,
		`select * from read_csv('s3://bucket/secret.csv')`, `select * from read_csv('s3://bucket/backups-private/secret.csv')`,
		`select * from read_csv('s3://bucket/backups/../secret.csv')`, `select * from read_csv('s3://bucket/backups/%2e%2e/secret.csv')`,
		`select * from read_csv('s3://bucket/*/secret.csv')`, `select * from read_csv('s3://another/secret.csv')`,
		`select * from read_text('s3://bucket/secret.csv')`, `select * from read_blob('s3://bucket/backups/../secret.csv')`,
		`select * from glob('s3://bucket/**')`, `select * from glob('s3://bucket/other/*')`,
		`select * from read_text('` + endpoint + `/bucket/secret.csv')`, `select * from read_text('/etc/hosts')`,
		`select * from read_csv(['s3://bucket/backups/inside.csv', 's3://bucket/secret.csv'])`,
		`select * from duckdb_secrets(redact=false)`, `set allowed_directories = ['s3://']`, `copy (select 1) to 's3://bucket/backups/new.csv'`,
	} {
		if sink, err := guardedQuery(source, statement, guard); err == nil {
			t.Errorf("%s answered %v", statement, sink.rows)
		} else if strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: %v", statement, err)
		}
	}
	for _, outsidePath := range []string{"../secret.csv", "deep/../../secret.csv"} {
		if content, err := source.ReadFile(context.Background(), outsidePath); err == nil {
			t.Errorf("%s: %s", outsidePath, *content.Text)
		}
		if described, err := source.DescribeFiles(context.Background(), outsidePath); err == nil {
			t.Errorf("%s: %+v", outsidePath, described)
		}
	}
	if page, err := source.ListFiles(context.Background(), "../", ""); err == nil && len(page.Entries) > 0 {
		t.Errorf("listing ../: %+v", page)
	}
	if sink, err := guardedQuery(source, "select * from duckdb_secrets()", guard); err == nil && strings.Contains(strings.ToLower(toText(sink.rows)), "secret=secret") {
		t.Errorf("the secret key: %v", sink.rows)
	}
	if _, err := os.Stat(filepath.Join(fake.root, "backups", "new.csv")); err == nil {
		t.Error("a file was written")
	}
}

func toText(rows [][]any) string {
	var texts []string
	for _, row := range rows {
		for _, cell := range row {
			if text, isText := cell.(string); isText {
				texts = append(texts, text)
			}
		}
	}
	return strings.Join(texts, " ")
}

func TestGuardedStatements(t *testing.T) {
	source, _ := openOffline(t, "", map[string]string{"x.csv": "id\n1\n"})
	source.confined = true
	startDuckDB(t, source)
	plan, err := guardedQuery(source, `select count(*) from "x.csv"`, core.QueryGuard{Timeout: 20 * time.Second, Explain: true})
	if err != nil || !strings.Contains(toText(plan.rows), "READ_CSV") {
		t.Errorf("plan: %v %v", plan.rows, err)
	}
	if _, err := guardedQuery(source, `delete from x`, core.QueryGuard{Timeout: 20 * time.Second, Explain: true}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("explain of a write: %v", err)
	}
	startedAt := time.Now()
	_, err = guardedQuery(source, "select count(*) from range(10000000) a, range(10000000) b where a.range % 7 = b.range % 5", core.QueryGuard{Timeout: 300 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "stopped after 300ms") || time.Since(startedAt) > 10*time.Second {
		t.Errorf("a long statement: %v after %s", err, time.Since(startedAt))
	}
}

// DuckDB takes connection settings from the query part of an s3:// address; they must not lead a statement elsewhere.
func TestConfinedSourceReachesNoOtherServer(t *testing.T) {
	source, _ := openOffline(t, "", map[string]string{"inside.csv": "id,word\n1,visible\n", "deep/more.csv": "id,word\n2,visible\n"})
	source.confined = true
	var contacts atomic.Int64
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		contacts.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer elsewhere.Close()
	startDuckDB(t, source)
	settings := "s3_endpoint=" + strings.TrimPrefix(elsewhere.URL, "http://") + "&s3_use_ssl=false&s3_url_style=path"
	for _, statement := range []string{
		`select * from read_csv('s3://bucket/backups/inside.csv?` + settings + `')`,
		`select * from read_text('s3://bucket/backups/inside.csv?` + settings + `')`,
		`select * from read_text('s3://bucket/backups/inside.csv?s3_' || '` + strings.TrimPrefix(settings, "s3_") + `')`,
		`select * from "s3://bucket/backups/inside.csv?` + settings + `"`,
		`select * from "inside.csv?` + settings + `"`,
		`select * from glob('s3://bucket/backups/*?` + settings + `')`,
	} {
		_, _ = guardedQuery(source, statement, core.QueryGuard{Timeout: 5 * time.Second})
		if count := contacts.Swap(0); count > 0 {
			t.Errorf("%d requests to another server: %s", count, statement)
		}
	}
}
