package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/settings"
	"dbpad/internal/source/ch"
	"dbpad/internal/source/pg"
	"dbpad/internal/store"
)

const localPostgres16Tools = "/opt/homebrew/opt/postgresql@16/bin"

type fakeDialogs struct {
	openPath, savePath string
	lastOpen           OpenDialogOptions
	lastSave           SaveDialogOptions
}

func (dialogs *fakeDialogs) OpenFile(options OpenDialogOptions) (string, error) {
	dialogs.lastOpen = options
	return dialogs.openPath, nil
}
func (dialogs *fakeDialogs) SaveFile(options SaveDialogOptions) (string, error) {
	dialogs.lastSave = options
	return dialogs.savePath, nil
}

type jobsFixture struct {
	t        *testing.T
	handler  http.Handler
	settings *settings.Store
	dialogs  *fakeDialogs
	pgPort   int
}

func newJobsFixture(t *testing.T, withClickHouse bool) jobsFixture {
	t.Helper()
	pgPort := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	base := core.Profile{ID: "rw", Name: "rw", Kind: core.KindPostgres, Host: "127.0.0.1", Port: pgPort, Database: "postgres", User: "dbpad"}
	readOnly, prod := base, base
	readOnly.ID, readOnly.Name, readOnly.ReadOnly = "ro", "ro", true
	prod.ID, prod.Name, prod.Prod = "prod", "prod", true
	profiles := []core.Profile{base, readOnly, prod}
	openers := map[core.Kind]core.Opener{core.KindPostgres: pg.Open}
	if withClickHouse {
		profiles = append(profiles, core.Profile{ID: "ch", Name: "ch", Kind: core.KindClickHouse, Host: "127.0.0.1",
			Port: coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT"), Protocol: "http", Database: "default", User: "default"})
		openers[core.KindClickHouse] = ch.Open
	}
	lookup := func(profileID string) (core.Profile, bool) {
		for _, profile := range profiles {
			if profile.ID == profileID {
				return profile, true
			}
		}
		return core.Profile{}, false
	}
	manager := core.NewManager(openers, coretest.NoSecrets{}, lookup)
	t.Cleanup(manager.CloseAll)
	historyStore, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = historyStore.Close() })
	settingsStore := settings.NewStore(filepath.Join(t.TempDir(), "settings.yaml"))
	if err := settingsStore.SetPostgresBinDir(localPostgres16Tools); err != nil {
		t.Skip("postgresql@16 tools not installed")
	}
	dialogs := &fakeDialogs{}
	handler := New(Config{
		Runner: manager, Schemas: manager, ListProfiles: func() []core.Profile { return profiles }, ProfileByID: lookup,
		Passwords: fakePasswords{map[string]string{}}, History: historyStore, Settings: settingsStore, Dialogs: dialogs,
		StaticFiles: fstest.MapFS{"index.html": {Data: []byte("x")}},
	})
	return jobsFixture{t: t, handler: handler, settings: settingsStore, dialogs: dialogs, pgPort: pgPort}
}

func (fix jobsFixture) postJSON(path string, body any) (int, map[string]any) {
	fix.t.Helper()
	encoded, _ := json.Marshal(body)
	response := send(fix.handler, "POST", path, string(encoded), nil)
	var decoded map[string]any
	_ = json.Unmarshal(response.Body.Bytes(), &decoded)
	return response.Code, decoded
}

// finish reads the job's event stream to its end and returns the done event.
func (fix jobsFixture) finish(jobID string) map[string]any {
	fix.t.Helper()
	response := send(fix.handler, "GET", "/api/jobs/"+jobID+"/events", "", nil)
	var doneEvent map[string]any
	sawProgress := false
	for _, rawLine := range strings.Split(strings.TrimSpace(response.Body.String()), "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(rawLine), &event); err != nil {
			fix.t.Fatalf("bad event %q", rawLine)
		}
		switch event["type"] {
		case "progress":
			sawProgress = true
		case "done":
			doneEvent = event
		}
	}
	if doneEvent == nil || !sawProgress {
		fix.t.Fatalf("incomplete event stream: %s", response.Body.String())
	}
	return doneEvent
}

func (fix jobsFixture) exec(database string, statements ...string) {
	fix.t.Helper()
	connection, err := pgx.Connect(context.Background(), fmt.Sprintf("postgres://dbpad@127.0.0.1:%d/%s?sslmode=disable", fix.pgPort, database))
	if err != nil {
		fix.t.Fatal(err)
	}
	defer connection.Close(context.Background())
	for _, statement := range statements {
		if _, err := connection.Exec(context.Background(), statement); err != nil {
			fix.t.Fatalf("%s: %v", statement, err)
		}
	}
}

func (fix jobsFixture) freshDatabase(name string) {
	fix.t.Helper()
	fix.exec("postgres", "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)", "CREATE DATABASE "+name)
	fix.t.Cleanup(func() { fix.exec("postgres", "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") })
}

func TestToolsAndSettingsEndpoints(t *testing.T) {
	fix := newJobsFixture(t, false)
	response := send(fix.handler, "GET", "/api/tools", "", nil)
	var found map[string]any
	decodeRecorder(t, response, &found)
	psql, _ := found["psql"].(map[string]any)
	if psql == nil || psql["major"] != "16" || !strings.HasPrefix(psql["path"].(string), localPostgres16Tools) || found["binDir"] != localPostgres16Tools {
		t.Fatalf("tools %v", found)
	}
	fakeDirectory := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeDirectory, "pg_dump"), []byte("#!/bin/sh\necho 'pg_dump (PostgreSQL) 14.2'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if status, _ := fix.putSettings(fakeDirectory); status != http.StatusOK {
		t.Fatalf("put settings %d", status)
	}
	response = send(fix.handler, "GET", "/api/tools", "", nil)
	found = map[string]any{}
	decodeRecorder(t, response, &found)
	if found["psql"] != nil || found["pgDump"].(map[string]any)["major"] != "14" {
		t.Fatalf("tools after settings change: %v", found)
	}
	if status, _ := fix.putSettings("/no/such/folder"); status != http.StatusBadRequest {
		t.Fatalf("a missing folder must be refused, got %d", status)
	}
}

func (fix jobsFixture) putSettings(directory string) (int, string) {
	encoded, _ := json.Marshal(map[string]string{"postgresBinDir": directory})
	response := send(fix.handler, "PUT", "/api/settings", string(encoded), nil)
	return response.Code, response.Body.String()
}

func TestDialogEndpoints(t *testing.T) {
	fix := newJobsFixture(t, false)
	fix.dialogs.openPath = "/tmp/a.sql"
	status, body := fix.postJSON("/api/dialog/open", map[string]any{"title": "Pick", "filters": []DialogFilter{{Name: "SQL", Pattern: "*.sql"}}, "directory": true})
	if status != 200 || body["path"] != "/tmp/a.sql" || !fix.dialogs.lastOpen.Directory || fix.dialogs.lastOpen.Filters[0].Pattern != "*.sql" {
		t.Fatalf("open: %d %v %+v", status, body, fix.dialogs.lastOpen)
	}
	status, body = fix.postJSON("/api/dialog/save", map[string]any{"title": "Save", "defaultName": "x_dump.sql"})
	if status != 200 || body["path"] != nil || fix.dialogs.lastSave.DefaultName != "x_dump.sql" {
		t.Fatalf("a cancelled save must answer null: %d %v", status, body)
	}
}

func TestRestoreSafetyAndRoundTrip(t *testing.T) {
	fix := newJobsFixture(t, false)
	fix.freshDatabase("dbpad_http_restore")
	dumpPath := filepath.Join(t.TempDir(), "d.sql")
	_ = os.WriteFile(dumpPath, []byte("CREATE TABLE r (id int);\nINSERT INTO r VALUES (1),(2),(3);\n"), 0o600)
	request := func(profileID string, extra map[string]any) map[string]any {
		body := map[string]any{"profileId": profileID, "database": "dbpad_http_restore", "filePath": dumpPath, "singleTransaction": true, "stopOnError": true}
		for key, value := range extra {
			body[key] = value
		}
		return body
	}
	if status, body := fix.postJSON("/api/jobs/restore", request("ro", nil)); status != http.StatusForbidden || !strings.Contains(body["message"].(string), "read-only") {
		t.Fatalf("read-only must be refused: %d %v", status, body)
	}
	if status, body := fix.postJSON("/api/jobs/restore", request("prod", nil)); status != http.StatusPreconditionRequired || body["confirmationRequired"] != true {
		t.Fatalf("prod needs the typed database name: %d %v", status, body)
	}
	if status, _ := fix.postJSON("/api/jobs/restore", request("prod", map[string]any{"confirmDatabase": "wrong"})); status != http.StatusPreconditionRequired {
		t.Fatalf("a wrong confirmation must be refused, got %d", status)
	}
	status, body := fix.postJSON("/api/jobs/restore", request("prod", map[string]any{"confirmDatabase": "dbpad_http_restore"}))
	if status != http.StatusAccepted {
		t.Fatalf("confirmed prod restore: %d %v", status, body)
	}
	done := fix.finish(body["jobId"].(string))
	if done["exitCode"] != float64(0) || done["errors"] != float64(0) {
		t.Fatalf("done %v", done)
	}
	var rowCount int
	connection, _ := pgx.Connect(context.Background(), fmt.Sprintf("postgres://dbpad@127.0.0.1:%d/dbpad_http_restore?sslmode=disable", fix.pgPort))
	defer connection.Close(context.Background())
	if err := connection.QueryRow(context.Background(), "SELECT count(*) FROM r").Scan(&rowCount); err != nil || rowCount != 3 {
		t.Fatalf("rows %d %v", rowCount, err)
	}
	if status, _ := fix.postJSON("/api/jobs/restore", request("rw", map[string]any{"filePath": "/no/such/file.sql"})); status != http.StatusBadRequest {
		t.Fatalf("missing file: %d", status)
	}
}

func TestExportRefusesOlderPgDumpAndRunsWithMatchingOne(t *testing.T) {
	fix := newJobsFixture(t, false)
	fix.freshDatabase("dbpad_http_export")
	fix.exec("dbpad_http_export", "CREATE TABLE e (id int)", "INSERT INTO e VALUES (1),(2)")
	output := filepath.Join(t.TempDir(), "out.sql")
	body := map[string]any{"profileId": "ro", "database": "dbpad_http_export", "content": "all", "format": "plain", "outputPath": output, "noOwner": true, "noPrivileges": true}

	oldDirectory := t.TempDir()
	_ = os.WriteFile(filepath.Join(oldDirectory, "pg_dump"), []byte("#!/bin/sh\necho 'pg_dump (PostgreSQL) 14.2'\n"), 0o755)
	if status, _ := fix.putSettings(oldDirectory); status != http.StatusOK {
		t.Fatal("settings")
	}
	status, answer := fix.postJSON("/api/jobs/export", body)
	want := "pg_dump 14 can't dump a Postgres 16 server. Install Postgres 16 client tools (e.g. `brew install postgresql@16`) or set the binaries folder in Settings."
	if status != http.StatusUnprocessableEntity || answer["message"] != want {
		t.Fatalf("version refusal: %d %v", status, answer)
	}
	if _, err := os.Stat(output); err == nil {
		t.Fatal("nothing may be written when the version check fails")
	}

	if status, _ := fix.putSettings(localPostgres16Tools); status != http.StatusOK {
		t.Fatal("settings")
	}
	status, answer = fix.postJSON("/api/jobs/export", body) // a read-only profile may export: pg_dump only reads
	if status != http.StatusAccepted {
		t.Fatalf("export: %d %v", status, answer)
	}
	if done := fix.finish(answer["jobId"].(string)); done["exitCode"] != float64(0) {
		t.Fatalf("done %v", done)
	}
	if content, err := os.ReadFile(output); err != nil || !strings.Contains(string(content), "CREATE TABLE public.e") {
		t.Fatalf("dump file: %v", err)
	}
}

func TestFileWriteStreamsMoreThanTheBodyCap(t *testing.T) {
	fix := newJobsFixture(t, false)
	path := filepath.Join(t.TempDir(), "big.csv")
	payload := strings.Repeat("0123456789abcdef", (maxRequestBodyBytes/16)+1000) // just over 10 MiB
	response := send(fix.handler, "POST", "/api/files/write?path="+path, payload, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
	if info, err := os.Stat(path); err != nil || info.Size() != int64(len(payload)) {
		t.Fatalf("file %v %v", info, err)
	}
	if response := send(fix.handler, "POST", "/api/files/write?path=relative.csv", "x", nil); response.Code != http.StatusBadRequest {
		t.Fatalf("relative path: %d", response.Code)
	}
}

func TestDumpInspect(t *testing.T) {
	fix := newJobsFixture(t, false)
	directory := t.TempDir()
	custom := filepath.Join(directory, "a.dump")
	plain := filepath.Join(directory, "a.sql")
	_ = os.WriteFile(custom, []byte("PGDMP\x01\x0e"), 0o600)
	_ = os.WriteFile(plain, []byte("SET x = 1;\n"), 0o600)
	for path, want := range map[string]string{custom: "custom", plain: "plain"} {
		status, body := fix.postJSON("/api/dump/inspect", map[string]any{"path": path})
		if status != 200 || body["format"] != want || body["sizeBytes"].(float64) <= 0 {
			t.Fatalf("%s: %d %v", path, status, body)
		}
	}
	if status, _ := fix.postJSON("/api/dump/inspect", map[string]any{"path": "/no/such/file"}); status != http.StatusBadRequest {
		t.Fatalf("missing: %d", status)
	}
}
