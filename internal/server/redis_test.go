package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/alicebob/miniredis/v2"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	redissource "dbpad/internal/source/redis"
	"dbpad/internal/store"
)

type redisFixture struct {
	handler      http.Handler
	redisServer  *miniredis.Miniredis
	historyStore *store.Store
}

func newRedisFixture(t *testing.T) redisFixture {
	t.Helper()
	redisServer := miniredis.RunT(t)
	port, err := strconv.Atoi(redisServer.Port())
	if err != nil {
		t.Fatal(err)
	}
	base := core.Profile{Kind: core.KindRedis, Host: redisServer.Host(), Port: port}
	writable, readOnly, prod := base, base, base
	writable.ID, writable.Name = "cache", "Cache"
	readOnly.ID, readOnly.Name, readOnly.ReadOnly = "ro", "Read only", true
	prod.ID, prod.Name, prod.Prod = "prod", "Prod Cache", true
	profiles := []core.Profile{writable, readOnly, prod, {ID: "pg", Name: "PG", Kind: core.KindPostgres, Host: "localhost"}}
	profileByID := func(profileID string) (core.Profile, bool) {
		for _, profile := range profiles {
			if profile.ID == profileID {
				return profile, true
			}
		}
		return core.Profile{}, false
	}
	manager := core.NewManager(map[core.Kind]core.Opener{core.KindRedis: redissource.Open}, coretest.NoSecrets{}, profileByID)
	t.Cleanup(manager.CloseAll)
	historyStore, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = historyStore.Close() })
	handler := New(Config{
		Runner:       fakeRunner{},
		ListProfiles: func() []core.Profile { return profiles },
		ProfileByID:  profileByID,
		Passwords:    fakePasswords{map[string]string{}},
		History:      historyStore,
		KeyValues:    manager,
		StaticFiles:  fstest.MapFS{"index.html": {Data: []byte("x")}},
	})
	return redisFixture{handler: handler, redisServer: redisServer, historyStore: historyStore}
}

func (fixture redisFixture) post(path string, body string) *httptest.ResponseRecorder {
	return send(fixture.handler, "POST", path, body, nil)
}

func (fixture redisFixture) historyStatements(t *testing.T, profileID string) []string {
	t.Helper()
	entries, err := fixture.historyStore.SearchHistory(context.Background(), profileID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	statements := make([]string, 0, len(entries))
	for index := len(entries) - 1; index >= 0; index-- { // oldest first
		statements = append(statements, entries[index].Statement)
	}
	return statements
}

func TestRedisBrowseEndpoints(t *testing.T) {
	fixture := newRedisFixture(t)
	fixture.redisServer.Set("user:1", "Rahul")
	fixture.redisServer.Set("user:2", "Asha")
	fixture.redisServer.Set("other", "x")
	fixture.redisServer.HSet("profile", "name", "Rahul")
	fixture.redisServer.DB(2).Set("in-two", "x")

	var databases struct {
		Databases []core.KeyValueDatabase `json:"databases"`
		Count     int                     `json:"count"`
	}
	response := send(fixture.handler, "GET", "/api/profiles/cache/redis/databases", "", nil)
	decodeRecorder(t, response, &databases)
	if response.Code != 200 || databases.Count != 16 || len(databases.Databases) != 1 || databases.Databases[0].Keys != 4 {
		t.Fatalf("databases: %d %s", response.Code, response.Body)
	}

	var keyPage struct {
		Keys   []core.KeyInfo `json:"keys"`
		Cursor string         `json:"cursor"`
		Done   bool           `json:"done"`
	}
	response = send(fixture.handler, "GET", "/api/profiles/cache/redis/keys?db=0&match=user:*&cursor=0&count=100", "", nil)
	decodeRecorder(t, response, &keyPage)
	if response.Code != 200 || len(keyPage.Keys) != 2 || !keyPage.Done || keyPage.Cursor != "0" || keyPage.Keys[0].Type != "string" {
		t.Fatalf("keys: %d %s", response.Code, response.Body)
	}
	response = send(fixture.handler, "GET", "/api/profiles/cache/redis/keys?db=2", "", nil)
	decodeRecorder(t, response, &keyPage)
	if len(keyPage.Keys) != 1 || keyPage.Keys[0].Key != "in-two" {
		t.Fatalf("db=2 keys: %s", response.Body)
	}

	response = send(fixture.handler, "GET", "/api/profiles/cache/redis/key?db=0&key=profile", "", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"type":"hash"`) || !strings.Contains(response.Body.String(), `"length":1`) ||
		!strings.Contains(response.Body.String(), `"ttlMs":-1`) {
		t.Fatalf("key detail: %d %s", response.Code, response.Body)
	}
	if missing := send(fixture.handler, "GET", "/api/profiles/cache/redis/key?db=0&key=nope", "", nil); missing.Code != http.StatusNotFound {
		t.Errorf("missing key: %d %s", missing.Code, missing.Body)
	}

	// db accepted as a number and as text
	for _, body := range []string{`{"db":0,"key":"profile"}`, `{"db":"0","key":"profile"}`, `{"key":"profile"}`} {
		response = fixture.post("/api/profiles/cache/redis/value", body)
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"rows":[["name","Rahul"]]`) ||
			!strings.Contains(response.Body.String(), `"columns":[{"name":"field","type":"string"},{"name":"value","type":"string"}]`) {
			t.Errorf("value %s: %d %s", body, response.Code, response.Body)
		}
	}
	if missing := fixture.post("/api/profiles/cache/redis/value", `{"db":0,"key":"nope"}`); missing.Code != http.StatusNotFound {
		t.Errorf("value of a missing key: %d", missing.Code)
	}
	if bad := fixture.post("/api/profiles/cache/redis/value", `{"db":0,"key":"profile","cursor":"x"}`); bad.Code != http.StatusBadRequest {
		t.Errorf("bad cursor: %d %s", bad.Code, bad.Body)
	}
}

func TestRedisEndpointsRejectBadRequests(t *testing.T) {
	fixture := newRedisFixture(t)
	for path, wantStatus := range map[string]int{
		"/api/profiles/cache/redis/keys?db=abc":         http.StatusBadRequest,
		"/api/profiles/cache/redis/keys?db=-1":          http.StatusBadRequest,
		"/api/profiles/cache/redis/keys?count=0":        http.StatusBadRequest,
		"/api/profiles/cache/redis/keys?cursor=zzz":     http.StatusBadRequest,
		"/api/profiles/cache/redis/key?db=0":            http.StatusBadRequest,
		"/api/profiles/pg/redis/databases":              http.StatusUnprocessableEntity,
		"/api/profiles/nope/redis/databases":            http.StatusNotFound,
		"/api/profiles/cache/redis/keys?db=0&count=100": http.StatusOK,
	} {
		if response := send(fixture.handler, "GET", path, "", nil); response.Code != wantStatus {
			t.Errorf("%s: %d %s, want %d", path, response.Code, response.Body, wantStatus)
		}
	}
	if response := fixture.post("/api/profiles/cache/redis/value", `{"db":"x","key":"k"}`); response.Code != http.StatusBadRequest {
		t.Errorf("bad db in the body: %d", response.Code)
	}
	if response := fixture.post("/api/profiles/cache/redis/value", `{not json`); response.Code != http.StatusBadRequest {
		t.Errorf("bad JSON: %d", response.Code)
	}
	if response := fixture.post("/api/profiles/cache/redis/edit/preview", `{"db":0,"key":"k","keyType":"string","edits":[]}`); response.Code != http.StatusBadRequest {
		t.Errorf("empty edits: %d %s", response.Code, response.Body)
	}
}

func TestRedisEditPreviewAndApply(t *testing.T) {
	fixture := newRedisFixture(t)
	fixture.redisServer.HSet("user:42", "name", "Old")
	editBody := `{"db":0,"key":"user:42","keyType":"hash","edits":[{"op":"hset","field":"name","value":"Rahul"},{"op":"hdel","field":"missing"}]}`

	preview := fixture.post("/api/profiles/cache/redis/edit/preview", editBody)
	wantCommands := `{"commands":["HSET \"user:42\" \"name\" \"Rahul\"","HDEL \"user:42\" \"missing\""]}`
	if preview.Code != 200 || strings.TrimSpace(preview.Body.String()) != wantCommands {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body)
	}
	if fixture.redisServer.HGet("user:42", "name") != "Old" {
		t.Fatal("preview must not change anything")
	}

	apply := fixture.post("/api/profiles/cache/redis/edit/apply", editBody)
	if apply.Code != 200 || strings.TrimSpace(apply.Body.String()) != wantCommands {
		t.Fatalf("apply: %d %s", apply.Code, apply.Body)
	}
	if fixture.redisServer.HGet("user:42", "name") != "Rahul" {
		t.Error("edit not applied")
	}
	statements := fixture.historyStatements(t, "cache")
	if len(statements) != 1 || statements[0] != "HSET \"user:42\" \"name\" \"Rahul\"\nHDEL \"user:42\" \"missing\"" {
		t.Errorf("history: %q (one entry, commands joined by a newline)", statements)
	}

	mismatch := fixture.post("/api/profiles/cache/redis/edit/apply", `{"db":0,"key":"user:42","keyType":"string","edits":[{"op":"set","value":"x"}]}`)
	if mismatch.Code != http.StatusConflict || !strings.Contains(mismatch.Body.String(), "hash") {
		t.Errorf("type mismatch: %d %s", mismatch.Code, mismatch.Body)
	}
	if len(fixture.historyStatements(t, "cache")) != 1 {
		t.Error("a refused edit is not recorded")
	}
	if wrongOperation := fixture.post("/api/profiles/cache/redis/edit/apply", `{"db":0,"key":"user:42","keyType":"hash","edits":[{"op":"set","value":"x"}]}`); wrongOperation.Code != http.StatusBadRequest {
		t.Errorf("operation of another type: %d", wrongOperation.Code)
	}
}

func TestRedisEditsOnReadOnlyProfileAreForbidden(t *testing.T) {
	fixture := newRedisFixture(t)
	fixture.redisServer.Set("k", "v")
	body := `{"db":0,"key":"k","keyType":"string","edits":[{"op":"set","value":"x"}]}`
	response := fixture.post("/api/profiles/ro/redis/edit/apply", body)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "read-only") {
		t.Fatalf("%d %s", response.Code, response.Body)
	}
	if got, _ := fixture.redisServer.Get("k"); got != "v" {
		t.Error("the key changed")
	}
	if preview := fixture.post("/api/profiles/ro/redis/edit/preview", body); preview.Code != 200 {
		t.Errorf("a preview changes nothing and is allowed: %d", preview.Code)
	}
}

func TestRedisProdEditsNeedTheTypedKey(t *testing.T) {
	fixture := newRedisFixture(t)
	fixture.redisServer.Set("session:9", "v")
	edit := func(confirmKey string) *httptest.ResponseRecorder {
		return fixture.post("/api/profiles/prod/redis/edit/apply",
			`{"db":0,"key":"session:9","keyType":"string","edits":[{"op":"set","value":"x"}],"confirmKey":"`+confirmKey+`"}`)
	}
	for _, confirmKey := range []string{"", "session", "Prod Cache"} {
		response := edit(confirmKey)
		if response.Code != http.StatusPreconditionRequired || !strings.Contains(response.Body.String(), `"confirmationRequired":true`) ||
			!strings.Contains(response.Body.String(), "session:9") {
			t.Fatalf("confirmKey %q: %d %s", confirmKey, response.Code, response.Body)
		}
	}
	if got, _ := fixture.redisServer.Get("session:9"); got != "v" {
		t.Fatal("an unconfirmed prod edit must not run")
	}
	if response := edit("session:9"); response.Code != 200 {
		t.Fatalf("confirmed: %d %s", response.Code, response.Body)
	}
	if got, _ := fixture.redisServer.Get("session:9"); got != "x" {
		t.Error("the confirmed edit did not run")
	}
}

func TestRedisCommandConsole(t *testing.T) {
	fixture := newRedisFixture(t)
	command := func(profileID string, db string, commandLine string, confirm string) *httptest.ResponseRecorder {
		body := `{"db":` + db + `,"command":` + strconv.Quote(commandLine) + `,"confirm":` + strconv.Quote(confirm) + `}`
		return fixture.post("/api/profiles/"+profileID+"/redis/command", body)
	}

	response := command("cache", "0", `SET "my key" "a b"`, "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"reply":"OK"`) || !strings.Contains(response.Body.String(), `"durationMs":`) {
		t.Fatalf("SET: %d %s", response.Code, response.Body)
	}
	if got, _ := fixture.redisServer.Get("my key"); got != "a b" {
		t.Errorf("value %q", got)
	}
	fixture.redisServer.HSet("h", "a", "1")
	if response = command("cache", "0", "HGETALL h", ""); !strings.Contains(response.Body.String(), `"reply":["a","1"]`) {
		t.Errorf("array reply: %s", response.Body)
	}
	if response = command("cache", "0", "GET nothing", ""); !strings.Contains(response.Body.String(), `"reply":null`) {
		t.Errorf("nil reply: %s", response.Body)
	}

	// a Redis error is a normal 200 answer
	response = command("cache", "0", `HGETALL "my key"`, "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"reply":{"error":"WRONGTYPE`) {
		t.Errorf("redis error: %d %s", response.Code, response.Body)
	}

	// never allowed: 400
	for _, commandLine := range []string{"SELECT 1", "MULTI", "client list", "AUTH x", "SUBSCRIBE c"} {
		response = command("cache", "0", commandLine, "Cache")
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "not supported in dbpad") {
			t.Errorf("%s: %d %s", commandLine, response.Code, response.Body)
		}
	}
	if response = command("cache", "0", `GET "open`, ""); response.Code != http.StatusBadRequest {
		t.Errorf("unterminated quote: %d", response.Code)
	}
	if response = command("cache", "0", "  ", ""); response.Code != http.StatusBadRequest {
		t.Errorf("empty command: %d", response.Code)
	}

	// dangerous: 428 until the connection name is typed
	response = command("cache", "0", "FLUSHDB", "")
	if response.Code != http.StatusPreconditionRequired || !strings.Contains(response.Body.String(), `"confirmationRequired":true`) || !strings.Contains(response.Body.String(), "Cache") {
		t.Fatalf("dangerous without confirm: %d %s", response.Code, response.Body)
	}
	if !fixture.redisServer.Exists("my key") {
		t.Fatal("the unconfirmed FLUSHDB ran")
	}
	if response = command("cache", "0", "FLUSHDB", "cache"); response.Code != http.StatusPreconditionRequired {
		t.Errorf("the confirmation is the connection name, not its id: %d", response.Code)
	}
	if response = command("cache", "0", "FLUSHDB", "Cache"); response.Code != 200 {
		t.Fatalf("confirmed: %d %s", response.Code, response.Body)
	}
	if fixture.redisServer.Exists("my key") {
		t.Error("the confirmed FLUSHDB did not run")
	}

	// read-only: 403 for anything but the allowlist
	fixture.redisServer.Set("a", "1")
	if response = command("ro", "0", "GET a", ""); response.Code != 200 || !strings.Contains(response.Body.String(), `"reply":"1"`) {
		t.Errorf("read-only GET: %d %s", response.Code, response.Body)
	}
	response = command("ro", "0", "SET a 2", "")
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "SET") {
		t.Errorf("read-only SET: %d %s", response.Code, response.Body)
	}
	if response = command("ro", "0", "FLUSHALL", "Read only"); response.Code != http.StatusForbidden {
		t.Errorf("read-only FLUSHALL: %d", response.Code)
	}
	if got, _ := fixture.redisServer.Get("a"); got != "1" {
		t.Error("a refused command ran")
	}

	// history: executed commands (also the one with a Redis error), never the refused ones
	statements := fixture.historyStatements(t, "cache")
	want := []string{`SET "my key" "a b"`, "HGETALL h", "GET nothing", `HGETALL "my key"`, "FLUSHDB"}
	if strings.Join(statements, "|") != strings.Join(want, "|") {
		t.Errorf("history %q, want %q", statements, want)
	}
}

func TestRedisCommandHistoryRecordsRedisErrorsAndMasksSecrets(t *testing.T) {
	fixture := newRedisFixture(t)
	fixture.redisServer.Set("text", "x")
	fixture.post("/api/profiles/cache/redis/command", `{"db":0,"command":"HGETALL text"}`)
	fixture.post("/api/profiles/cache/redis/command", `{"db":0,"command":"CONFIG SET requirepass hunter2","confirm":"Cache"}`)
	entries, err := fixture.historyStore.SearchHistory(context.Background(), "cache", "", 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("%v %v", entries, err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Statement, "hunter2") {
			t.Errorf("secret in history: %q", entry.Statement)
		}
		if entry.Database != "0" {
			t.Errorf("history database %q", entry.Database)
		}
		if entry.Statement == "HGETALL text" && !strings.Contains(entry.ErrorMessage, "WRONGTYPE") {
			t.Errorf("the error reply belongs in the history entry: %+v", entry)
		}
	}
}

func TestRedisProfileTestAndValidation(t *testing.T) {
	redisServer := miniredis.RunT(t)
	fixture := newManagementFixture(t)
	body := `{"name":"Local Redis","kind":"redis","host":"` + redisServer.Host() + `","port":` + redisServer.Port() + `}`

	response := send(fixture.handler, "POST", "/api/profiles/test", body, nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"ok":true`) {
		t.Fatalf("test: %d %s", response.Code, response.Body)
	}
	unreachable := send(fixture.handler, "POST", "/api/profiles/test", `{"name":"x","kind":"redis","host":"127.0.0.1","port":1}`, nil)
	if unreachable.Code != 200 || !strings.Contains(unreachable.Body.String(), `"ok":false`) {
		t.Errorf("unreachable: %d %s", unreachable.Code, unreachable.Body)
	}

	created := send(fixture.handler, "POST", "/api/profiles", body, nil)
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"kind":"redis"`) {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	badDatabase := send(fixture.handler, "POST", "/api/profiles", `{"name":"x","kind":"redis","host":"h","database":"abc"}`, nil)
	if badDatabase.Code != http.StatusBadRequest {
		t.Errorf("non-numeric database: %d %s", badDatabase.Code, badDatabase.Body)
	}
	goodDatabase := send(fixture.handler, "POST", "/api/profiles", `{"name":"x","kind":"redis","host":"h","database":"3"}`, nil)
	if goodDatabase.Code != http.StatusCreated {
		t.Errorf("numeric database: %d %s", goodDatabase.Code, goodDatabase.Body)
	}
}
