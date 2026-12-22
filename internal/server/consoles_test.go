package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"dbpad/internal/consoles"
	"dbpad/internal/core"
	"dbpad/internal/profiles"
	"dbpad/internal/source/ch"
	"dbpad/internal/source/pg"
	"dbpad/internal/store"
)

type consoleFixture struct {
	handler       http.Handler
	dataDirectory string
	profileID     string
}

func newConsoleFixture(t *testing.T) consoleFixture {
	t.Helper()
	directory := t.TempDir()
	registry, err := profiles.NewRegistry("", filepath.Join(directory, "personal.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	historyStore, err := store.Open(filepath.Join(directory, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = historyStore.Close() })
	consoleStore, err := consoles.NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}
	handler := New(Config{
		Runner: fakeRunner{}, ListProfiles: registry.List, ProfileByID: registry.ByID, Registry: registry,
		Openers:   map[core.Kind]core.Opener{core.KindPostgres: pg.Open, core.KindClickHouse: ch.Open},
		Passwords: fakePasswords{map[string]string{}}, History: historyStore, Consoles: consoleStore,
		StaticFiles: fstest.MapFS{"index.html": {Data: []byte("x")}},
	})
	created := send(handler, "POST", "/api/profiles", `{"name":"Local","kind":"postgres","host":"h","port":5432}`, nil)
	var profile struct {
		ID string `json:"id"`
	}
	decodeRecorder(t, created, &profile)
	return consoleFixture{handler: handler, dataDirectory: directory, profileID: profile.ID}
}

type consoleBody struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Database   string  `json:"database"`
	SizeBytes  int64   `json:"sizeBytes"`
	ModifiedAt string  `json:"modifiedAt"`
	Text       *string `json:"text"`
	Code       string  `json:"code"`
	Message    string  `json:"message"`
}

func (fixture consoleFixture) create(t *testing.T) consoleBody {
	t.Helper()
	response := send(fixture.handler, "POST", "/api/profiles/"+fixture.profileID+"/consoles", `{"database":"app"}`, nil)
	if response.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", response.Code, response.Body)
	}
	var body consoleBody
	decodeRecorder(t, response, &body)
	return body
}

func TestConsoleEndpointsLifecycle(t *testing.T) {
	fixture := newConsoleFixture(t)
	first := fixture.create(t)
	second := fixture.create(t)
	if first.Name != "console" || second.Name != "console_1" || first.Database != "app" || first.Text == nil || *first.Text != "" {
		t.Fatalf("created %+v %+v", first, second)
	}

	text := "select 'é世' as x;"
	encoded, _ := json.Marshal(map[string]string{"text": text})
	saved := send(fixture.handler, "PUT", "/api/consoles/"+first.ID, string(encoded), nil)
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body)
	}
	var savedBody consoleBody
	decodeRecorder(t, saved, &savedBody)
	if savedBody.SizeBytes != int64(len(text)) || savedBody.ModifiedAt == "" {
		t.Fatalf("saved %+v", savedBody)
	}
	onDisk, err := os.ReadFile(filepath.Join(fixture.dataDirectory, "consoles", fixture.profileID, "console.sql"))
	if err != nil || string(onDisk) != text {
		t.Fatalf("disk %q %v", onDisk, err)
	}

	var opened consoleBody
	decodeRecorder(t, send(fixture.handler, "GET", "/api/consoles/"+first.ID, "", nil), &opened)
	if opened.Text == nil || *opened.Text != text {
		t.Fatalf("opened %+v", opened)
	}

	var listing []consoleBody
	decodeRecorder(t, send(fixture.handler, "GET", "/api/profiles/"+fixture.profileID+"/consoles", "", nil), &listing)
	if len(listing) != 2 || listing[0].ID != first.ID {
		t.Fatalf("list newest first: %+v", listing)
	}

	renamed := send(fixture.handler, "PATCH", "/api/consoles/"+first.ID, `{"name":"report","database":"other"}`, nil)
	var renamedBody consoleBody
	decodeRecorder(t, renamed, &renamedBody)
	if renamed.Code != http.StatusOK || renamedBody.Name != "report" || renamedBody.Database != "other" {
		t.Fatalf("rename %d %s", renamed.Code, renamed.Body)
	}
	for _, badName := range []string{"../x", "a/b", ".hidden", strings.Repeat("n", 101), "console_1"} {
		encodedName, _ := json.Marshal(map[string]string{"name": badName})
		if response := send(fixture.handler, "PATCH", "/api/consoles/"+first.ID, string(encodedName), nil); response.Code != http.StatusBadRequest {
			t.Errorf("name %q: status %d", badName, response.Code)
		}
	}

	if response := send(fixture.handler, "DELETE", "/api/consoles/"+first.ID, "", nil); response.Code != http.StatusNoContent {
		t.Fatalf("delete %d", response.Code)
	}
	if response := send(fixture.handler, "GET", "/api/consoles/"+first.ID, "", nil); response.Code != http.StatusNotFound {
		t.Fatalf("deleted console: %d", response.Code)
	}
	trashed, _ := os.ReadDir(filepath.Join(fixture.dataDirectory, "consoles", ".trash"))
	if len(trashed) != 1 {
		t.Fatalf("trash %v", trashed)
	}
	if response := send(fixture.handler, "GET", "/api/profiles/unknown/consoles", "", nil); response.Code != http.StatusNotFound {
		t.Fatalf("unknown profile %d", response.Code)
	}
}

func TestSaveLargeConsoleOverHTTP(t *testing.T) {
	fixture := newConsoleFixture(t)
	created := fixture.create(t)
	large := strings.Repeat("select 'héllo' ; -- 0123456789\n", 5<<20/32)
	encoded, _ := json.Marshal(map[string]string{"text": large})
	if response := send(fixture.handler, "PUT", "/api/consoles/"+created.ID, string(encoded), nil); response.Code != http.StatusOK {
		t.Fatalf("5 MB save: %d %.200s", response.Code, response.Body)
	}
	var opened consoleBody
	decodeRecorder(t, send(fixture.handler, "GET", "/api/consoles/"+created.ID, "", nil), &opened)
	if opened.Text == nil || *opened.Text != large {
		t.Fatal("5 MB text did not round trip")
	}
}

func TestSaveConflictReturns409WithDiskText(t *testing.T) {
	fixture := newConsoleFixture(t)
	created := fixture.create(t)
	var first consoleBody
	decodeRecorder(t, send(fixture.handler, "PUT", "/api/consoles/"+created.ID, `{"text":"v1"}`, nil), &first)
	filePath := filepath.Join(fixture.dataDirectory, "consoles", fixture.profileID, "console.sql")
	if err := os.WriteFile(filePath, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := fileTimeAfter(t, filePath)
	if err := os.Chtimes(filePath, future, future); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(map[string]string{"text": "mine", "baseModifiedAt": first.ModifiedAt})
	conflict := send(fixture.handler, "PUT", "/api/consoles/"+created.ID, string(encoded), nil)
	var conflictBody consoleBody
	decodeRecorder(t, conflict, &conflictBody)
	if conflict.Code != http.StatusConflict || conflictBody.Code != "modified_on_disk" || conflictBody.Text == nil || *conflictBody.Text != "outside" || conflictBody.ModifiedAt == "" {
		t.Fatalf("conflict %d %s", conflict.Code, conflict.Body)
	}
	keepMine, _ := json.Marshal(map[string]string{"text": "mine", "baseModifiedAt": conflictBody.ModifiedAt})
	if response := send(fixture.handler, "PUT", "/api/consoles/"+created.ID, string(keepMine), nil); response.Code != http.StatusOK {
		t.Fatalf("keep mine %d %s", response.Code, response.Body)
	}
}

func TestDeletingProfileMovesItsConsolesToTrash(t *testing.T) {
	fixture := newConsoleFixture(t)
	created := fixture.create(t)
	send(fixture.handler, "PUT", "/api/consoles/"+created.ID, `{"text":"keep me"}`, nil)
	if response := send(fixture.handler, "DELETE", "/api/profiles/"+fixture.profileID, "", nil); response.Code != http.StatusNoContent {
		t.Fatalf("delete profile %d %s", response.Code, response.Body)
	}
	if _, err := os.Stat(filepath.Join(fixture.dataDirectory, "consoles", fixture.profileID)); err == nil {
		t.Fatal("console folder still in place")
	}
	trashed, _ := os.ReadDir(filepath.Join(fixture.dataDirectory, "consoles", ".trash"))
	if len(trashed) != 1 || !strings.HasPrefix(trashed[0].Name(), fixture.profileID+"-") {
		t.Fatalf("trash %v", trashed)
	}
	if content, err := os.ReadFile(filepath.Join(fixture.dataDirectory, "consoles", ".trash", trashed[0].Name(), "console.sql")); err != nil || string(content) != "keep me" {
		t.Fatalf("trashed text %q %v", content, err)
	}
}

// fileTimeAfter returns a modification time two seconds after the file's current one.
func fileTimeAfter(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime().Add(2 * time.Second)
}
