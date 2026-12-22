package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// exportAll runs the "All rows" export and returns the file content and the done event.
func (fix jobsFixture) exportAll(profileID string, sessionID string, sql string, format string, extra map[string]any) (string, map[string]any) {
	fix.t.Helper()
	path := filepath.Join(fix.t.TempDir(), "rows."+format)
	body := map[string]any{"sessionId": sessionID, "profileId": profileID, "sql": sql, "format": format, "outputPath": path}
	for key, value := range extra {
		body[key] = value
	}
	status, answer := fix.postJSON("/api/jobs/export-data", body)
	if status != http.StatusAccepted {
		fix.t.Fatalf("export-data: %d %v", status, answer)
	}
	done := fix.finish(answer["jobId"].(string))
	content, _ := os.ReadFile(path)
	if _, err := os.Stat(path + ".dbpad-partial"); err == nil {
		fix.t.Fatal("partial file left behind")
	}
	return string(content), done
}

const postgresRowsSQL = `select g as n, null::text as t, 'a"b' || chr(10) || 'c,d' as s, 9007199254740993::bigint as big, 'ünï ✓' as u
 from generate_series(1, 5000) g`

func TestExportAllRowsPostgresIgnoresTheRowCap(t *testing.T) {
	fix := newJobsFixture(t, false)
	content, done := fix.exportAll("rw", "tab-all", postgresRowsSQL, "csv", nil)
	if done["exitCode"] != float64(0) {
		t.Fatalf("done %v", done)
	}
	if !strings.HasPrefix(content, "n,t,s,big,u\r\n1,,\"a\"\"b\n") || !strings.Contains(content, "9007199254740993") || !strings.Contains(content, "ünï ✓") {
		t.Fatalf("csv head: %q", content[:min(len(content), 120)])
	}
	// header + 5000 rows, every row has an embedded newline → 5000 CRLF record terminators + 1 header
	if got := strings.Count(content, "\r\n"); got != 5001 {
		t.Fatalf("records: %d (the default row cap is 1000)", got)
	}

	content, _ = fix.exportAll("rw", "tab-all", "select 1 as n, null as t, 'x' || chr(10) as s, 'O''Reilly' as q", "sql", map[string]any{"tableName": "public.items"})
	want := "INSERT INTO \"public\".\"items\" (\"n\", \"t\", \"s\", \"q\") VALUES (1, NULL, 'x\n', 'O''Reilly');\n"
	if content != want {
		t.Fatalf("sql: %q", content)
	}
	content, _ = fix.exportAll("rw", "tab-all", "select 1 as n, null as t", "json", nil)
	if content != "[\n  {\"n\":1,\"t\":null}\n]\n" {
		t.Fatalf("json: %q", content)
	}
	content, _ = fix.exportAll("rw", "tab-all", "select 1 as n, null as t, 'a' as s", "csv", map[string]any{"nullAsBackslashN": true})
	if content != "n,t,s\r\n1,\\N,a\r\n" {
		t.Fatalf("csv with \\N: %q", content)
	}
	for _, format := range []string{"tsv", "jsonl", "markdown"} {
		if content, done := fix.exportAll("rw", "tab-all", "select 1 as n", format, nil); done["exitCode"] != float64(0) || content == "" {
			t.Fatalf("%s: %q %v", format, content, done)
		}
	}
}

func TestExportAllRowsUsesTheTabSessionAndRefusesWrites(t *testing.T) {
	fix := newJobsFixture(t, false)
	if status, lines := runQueryLines(t, fix.handler, "tab-temp", "rw", "create temp table dbpad_tmp_export as select 7 as v"); status != 200 || lines[len(lines)-1]["type"] != "done" {
		t.Fatalf("create temp: %v", lines)
	}
	content, done := fix.exportAll("rw", "tab-temp", "select * from dbpad_tmp_export", "csv", nil)
	if done["exitCode"] != float64(0) || content != "v\r\n7\r\n" {
		t.Fatalf("temp table must be visible: %q %v", content, done)
	}
	for _, sql := range []string{"insert into x values (1) returning id", "update x set a = 1 returning a", "delete from x", "with c as (delete from x returning *) select * from c", "select 1 into newtable"} {
		status, answer := fix.postJSON("/api/jobs/export-data", map[string]any{
			"sessionId": "tab-temp", "profileId": "rw", "sql": sql, "format": "csv", "outputPath": filepath.Join(t.TempDir(), "x.csv"),
		})
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("%q must be refused, got %d %v", sql, status, answer)
		}
	}
}

func TestExportAllRowsCancel(t *testing.T) {
	fix := newJobsFixture(t, false)
	path := filepath.Join(t.TempDir(), "never.csv")
	status, answer := fix.postJSON("/api/jobs/export-data", map[string]any{
		"sessionId": "tab-cancel", "profileId": "rw", "sql": "select pg_sleep(30)", "format": "csv", "outputPath": path,
	})
	if status != http.StatusAccepted {
		t.Fatalf("%d %v", status, answer)
	}
	jobID := answer["jobId"].(string)
	time.Sleep(700 * time.Millisecond)
	if response := send(fix.handler, "POST", "/api/jobs/"+jobID+"/cancel", "", nil); response.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d", response.Code)
	}
	done := fix.finish(jobID)
	if done["cancelled"] != true {
		t.Fatalf("done %v", done)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a cancelled export must not leave the file")
	}
	// the tab session survived the server-side cancel
	if _, lines := runQueryLines(t, fix.handler, "tab-cancel", "rw", "select 1"); lines[len(lines)-1]["type"] != "done" {
		t.Fatalf("session after cancel: %v", lines)
	}
}

func TestExportAllRowsClickHouse(t *testing.T) {
	fix := newJobsFixture(t, true)
	sql := `SELECT number AS n, CAST(NULL AS Nullable(String)) AS t, concat('a"b', char(10), 'c,d') AS s, toUInt64(18446744073709551615) AS big, 'ünï ✓' AS u FROM numbers(5000)`
	content, done := fix.exportAll("ch", "tab-ch", sql, "csv", nil)
	if done["exitCode"] != float64(0) {
		t.Fatalf("done %v", done)
	}
	if !strings.HasPrefix(content, "n,t,s,big,u\r\n0,,\"a\"\"b\n") || !strings.Contains(content, "18446744073709551615") || !strings.Contains(content, "ünï ✓") {
		t.Fatalf("csv head: %q", content[:min(len(content), 120)])
	}
	if got := strings.Count(content, "\r\n"); got != 5001 {
		t.Fatalf("records: %d", got)
	}
	content, _ = fix.exportAll("ch", "tab-ch", `SELECT 1 AS n, CAST(NULL AS Nullable(String)) AS t, concat('x', char(10), '\\', '''') AS s`, "sql", map[string]any{"tableName": "exported"})
	if content != "INSERT INTO `exported` (`n`, `t`, `s`) VALUES (1, NULL, 'x\n\\\\\\'');\n" {
		t.Fatalf("clickhouse sql: %q", content)
	}
	content, _ = fix.exportAll("ch", "tab-ch", `SELECT 1 AS n, CAST(NULL AS Nullable(String)) AS t`, "json", nil)
	var parsed []map[string]any
	if err := json.Unmarshal([]byte(content), &parsed); err != nil || len(parsed) != 1 || parsed[0]["t"] != nil {
		t.Fatalf("json: %q %v", content, err)
	}
	status, _ := fix.postJSON("/api/jobs/export-data", map[string]any{
		"sessionId": "tab-ch", "profileId": "ch", "sql": "INSERT INTO t SELECT 1", "format": "csv", "outputPath": filepath.Join(t.TempDir(), "x.csv"),
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("clickhouse INSERT … SELECT must be refused, got %d", status)
	}
}
