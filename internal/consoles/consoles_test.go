package consoles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dataDirectory := t.TempDir()
	store, err := NewStore(dataDirectory)
	if err != nil {
		t.Fatal(err)
	}
	return store, dataDirectory
}

func mustCreate(t *testing.T, store *Store, profileID string) Console {
	t.Helper()
	created, err := store.Create(profileID, "db")
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestCreateNumbersAndUniqueNames(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	var names []string
	for range 4 {
		names = append(names, mustCreate(t, store, "conn-a").Name)
	}
	if strings.Join(names, ",") != "console,console_1,console_2,console_3" {
		t.Fatalf("names = %v", names)
	}
	if other := mustCreate(t, store, "conn-b"); other.Name != "console" {
		t.Fatalf("other connection starts at console, got %q", other.Name)
	}
	if _, err := os.Stat(filepath.Join(dataDirectory, "consoles", "conn-a", "console_2.sql")); err != nil {
		t.Fatal(err)
	}
	// a file created outside dbpad is skipped by the numbering
	if err := os.WriteFile(filepath.Join(dataDirectory, "consoles", "conn-a", "console_4.sql"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if next := mustCreate(t, store, "conn-a"); next.Name != "console_5" {
		t.Fatalf("next = %q", next.Name)
	}
	listed, err := store.List("conn-a")
	if err != nil || len(listed) != 6 {
		t.Fatalf("list = %d %v", len(listed), err)
	}
}

func TestSaveLoadRoundTripUnicodeAndLarge(t *testing.T) {
	store, _ := newTestStore(t)
	created := mustCreate(t, store, "conn")
	unicodeText := "select 'héllo – 世界 🚀';\r\n-- ünï\n"
	if _, err := store.Save(created.ID, unicodeText, nil); err != nil {
		t.Fatal(err)
	}
	_, loaded, err := store.Open(created.ID)
	if err != nil || loaded != unicodeText {
		t.Fatalf("loaded %q %v", loaded, err)
	}
	large := strings.Repeat("select 1; -- 0123456789\n", 5<<20/25)
	saved, err := store.Save(created.ID, large, nil)
	if err != nil || saved.SizeBytes != int64(len(large)) {
		t.Fatalf("saved %v %v", saved.SizeBytes, err)
	}
	_, reloaded, err := store.Open(created.ID)
	if err != nil || reloaded != large {
		t.Fatalf("large round trip failed: %v", err)
	}
}

func TestSaveConflictOnExternalModification(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	created := mustCreate(t, store, "conn")
	saved, err := store.Save(created.ID, "mine v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	// saving again with the version we know works
	saved, err = store.Save(created.ID, "mine v2", &saved.ModifiedAt)
	if err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(dataDirectory, "consoles", "conn", "console.sql")
	if err := os.WriteFile(filePath, []byte("edited elsewhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := saved.ModifiedAt.Add(2 * time.Second)
	if err := os.Chtimes(filePath, later, later); err != nil {
		t.Fatal(err)
	}
	_, err = store.Save(created.ID, "mine v3", &saved.ModifiedAt)
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Text != "edited elsewhere" || !conflict.ModifiedAt.Equal(later) {
		t.Fatalf("expected conflict with disk text, got %v", err)
	}
	if onDisk, _ := os.ReadFile(filePath); string(onDisk) != "edited elsewhere" {
		t.Fatal("a conflicting save must not overwrite the file")
	}
	// Keep mine: save against the disk version
	if _, err := store.Save(created.ID, "mine v3", &conflict.ModifiedAt); err != nil {
		t.Fatal(err)
	}
	if onDisk, _ := os.ReadFile(filePath); string(onDisk) != "mine v3" {
		t.Fatal("keep mine did not write")
	}
}

func TestRenameValidation(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	first := mustCreate(t, store, "conn")
	second := mustCreate(t, store, "conn")
	for _, badName := range []string{"../x", "a/b", `a\b`, ".hidden", "", "   ", strings.Repeat("a", 101), "x..y", "tab\tname", "nul\x00x", ".."} {
		name := badName
		if _, err := store.Update(first.ID, ConsoleChanges{Name: &name}); err == nil {
			t.Errorf("name %q must be rejected", badName)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDirectory, "x.sql")); err == nil {
		t.Fatal("path traversal created a file")
	}
	taken := "CONSOLE"
	if _, err := store.Update(second.ID, ConsoleChanges{Name: &taken}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("expected name taken (case-insensitive), got %v", err)
	}
	good := "orders report.sql"
	renamed, err := store.Update(first.ID, ConsoleChanges{Name: &good})
	if err != nil || renamed.Name != "orders report" {
		t.Fatalf("rename: %v %v", renamed.Name, err)
	}
	if _, err := os.Stat(filepath.Join(dataDirectory, "consoles", "conn", "orders report.sql")); err != nil {
		t.Fatal(err)
	}
	longest := strings.Repeat("é", 100)
	if _, err := store.Update(first.ID, ConsoleChanges{Name: &longest}); err != nil {
		t.Fatalf("100 characters are allowed: %v", err)
	}
	database := "other"
	updated, err := store.Update(first.ID, ConsoleChanges{Database: &database})
	if err != nil || updated.Database != "other" {
		t.Fatal(err)
	}
}

func TestInvalidConnectionIDsCannotEscape(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	for _, badID := range []string{"..", "../evil", "a/b", ".trash", ""} {
		if _, err := store.Create(badID, "db"); err == nil {
			t.Errorf("connection id %q must be rejected", badID)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDirectory, "evil")); err == nil {
		t.Fatal("escaped the console root")
	}
}

func TestDeleteMovesToTrashAndPrunes(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	created := mustCreate(t, store, "conn")
	if _, err := store.Save(created.ID, "select 1", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(created.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Open(created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted console must be gone, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDirectory, "consoles", "conn", "console.sql")); err == nil {
		t.Fatal("file still in the folder")
	}
	trashed, _ := os.ReadDir(filepath.Join(dataDirectory, "consoles", ".trash"))
	if len(trashed) != 1 {
		t.Fatalf("trash has %d items", len(trashed))
	}
	trashedPath := filepath.Join(dataDirectory, "consoles", ".trash", trashed[0].Name())
	if content, _ := os.ReadFile(trashedPath); string(content) != "select 1" {
		t.Fatal("trashed file lost its text")
	}
	// fresh items survive pruning, old ones are removed
	if removed, err := store.PruneTrash(TrashRetention); err != nil || removed != 0 {
		t.Fatalf("prune fresh: %d %v", removed, err)
	}
	old := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(trashedPath, old, old); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.PruneTrash(TrashRetention); err != nil || removed != 1 {
		t.Fatalf("prune old: %d %v", removed, err)
	}
	// a name freed by deletion is reused
	if again := mustCreate(t, store, "conn"); again.Name != "console" {
		t.Fatalf("name = %q", again.Name)
	}
}

func TestProfileDeleteMovesFolder(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	created := mustCreate(t, store, "conn")
	if _, err := store.Save(created.ID, "select 2", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.MoveProfileToTrash("conn"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDirectory, "consoles", "conn")); err == nil {
		t.Fatal("folder still in place")
	}
	trashed, _ := os.ReadDir(filepath.Join(dataDirectory, "consoles", ".trash"))
	if len(trashed) != 1 || !strings.HasPrefix(trashed[0].Name(), "conn-") {
		t.Fatalf("trash = %v", trashed)
	}
	if content, err := os.ReadFile(filepath.Join(dataDirectory, "consoles", ".trash", trashed[0].Name(), "console.sql")); err != nil || string(content) != "select 2" {
		t.Fatalf("trashed console: %q %v", content, err)
	}
	if _, _, err := store.Open(created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("console id must be gone")
	}
	if err := store.MoveProfileToTrash("never-had-consoles"); err != nil {
		t.Fatal(err)
	}
}

func TestFileModes(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	created := mustCreate(t, store, "conn")
	if _, err := store.Save(created.ID, "x", nil); err != nil {
		t.Fatal(err)
	}
	folderDirectory := filepath.Join(dataDirectory, "consoles", "conn")
	expectMode := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode = %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	expectMode(filepath.Join(dataDirectory, "consoles"), 0o700)
	expectMode(folderDirectory, 0o700)
	expectMode(filepath.Join(folderDirectory, "console.sql"), 0o600)
	expectMode(filepath.Join(folderDirectory, ".consoles.json"), 0o600)
}

func TestSidecarWritesLeaveNoTempFilesAndSurviveRestart(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	created := mustCreate(t, store, "conn")
	database := "analytics"
	if _, err := store.Update(created.ID, ConsoleChanges{Database: &database}); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := store.Save(created.ID, "select 1", nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Open(created.ID); err != nil {
			t.Fatal(err)
		}
	}
	directoryEntries, _ := os.ReadDir(filepath.Join(dataDirectory, "consoles", "conn"))
	for _, directoryEntry := range directoryEntries {
		if strings.HasPrefix(directoryEntry.Name(), ".tmp-") {
			t.Fatalf("temp file left behind: %s", directoryEntry.Name())
		}
	}
	reopened, err := NewStore(dataDirectory)
	if err != nil {
		t.Fatal(err)
	}
	opened, text, err := reopened.Open(created.ID)
	if err != nil || text != "select 1" || opened.Database != "analytics" {
		t.Fatalf("after restart: %+v %q %v", opened, text, err)
	}
}

func TestListAdoptsExternalFilesAndDropsMissingOnes(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	created := mustCreate(t, store, "conn")
	folderDirectory := filepath.Join(dataDirectory, "consoles", "conn")
	if err := os.WriteFile(filepath.Join(folderDirectory, "from outside.sql"), []byte("select 3"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(folderDirectory, "console.sql")); err != nil {
		t.Fatal(err)
	}
	listed, err := store.List("conn")
	if err != nil || len(listed) != 1 || listed[0].Name != "from outside" {
		t.Fatalf("listed = %+v %v", listed, err)
	}
	if _, _, err := store.Open(created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestListIsNewestFirst(t *testing.T) {
	store, dataDirectory := newTestStore(t)
	first := mustCreate(t, store, "conn")
	second := mustCreate(t, store, "conn")
	older := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dataDirectory, "consoles", "conn", "console.sql"), older, older); err != nil {
		t.Fatal(err)
	}
	listed, _ := store.List("conn")
	if len(listed) != 2 || listed[0].ID != second.ID || listed[1].ID != first.ID {
		t.Fatalf("order = %+v", listed)
	}
}

func TestWindowsNameProblem(t *testing.T) {
	for _, name := range []string{"orders: today", "what?", "con", "NUL.txt", "ends."} {
		if windowsNameProblem(name) == "" {
			t.Errorf("%q should be refused on Windows", name)
		}
	}
	for _, name := range []string{"orders", "console 1", "v1.2 checks", "contacts"} {
		if problem := windowsNameProblem(name); problem != "" {
			t.Errorf("%q: %s", name, problem)
		}
	}
}
