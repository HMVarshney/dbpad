package profiles

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dbpad/internal/core"
)

func newTestRegistry(t *testing.T) (*Registry, string, string) {
	t.Helper()
	directory := t.TempDir()
	sharedPath := writeFile(t, directory, "shared.yaml", `
profiles:
  - {id: shared-ch, name: Shared ClickHouse, kind: clickhouse, host: ch.internal, prod: true}
`)
	personalPath := filepath.Join(directory, "personal.yaml")
	registry, err := NewRegistry(sharedPath, personalPath)
	if err != nil {
		t.Fatal(err)
	}
	return registry, sharedPath, personalPath
}

func TestRegistryCreateUpdateDeletePersistAndReload(t *testing.T) {
	registry, sharedPath, personalPath := newTestRegistry(t)

	created, err := registry.Create(Input{Name: "Prod ClickHouse", Kind: core.KindClickHouse, Host: "h", Port: 8123, Protocol: "http", Prod: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "prod-clickhouse-") || len(created.ID) != len("prod-clickhouse-")+4 {
		t.Errorf("unexpected id %q", created.ID)
	}
	if created.Origin != "personal" || !created.ReadOnly {
		t.Errorf("created %+v: want personal and read-only (prod default)", created)
	}
	explicitWritable := false
	second, err := registry.Create(Input{Name: "Local PG", Kind: core.KindPostgres, Host: "127.0.0.1", ReadOnly: &explicitWritable, Prod: true})
	if err != nil || second.ReadOnly {
		t.Fatalf("explicit read_only=false must win over prod: %+v %v", second, err)
	}
	updated, err := registry.Update(created.ID, Input{Name: "Prod CH renamed", Kind: core.KindClickHouse, Host: "h2", Port: 0, Database: "db", User: "u", TLS: true, Color: "red"})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != created.ID || updated.Host != "h2" || updated.ReadOnly {
		t.Errorf("updated %+v", updated)
	}

	reloaded, err := Load(sharedPath, personalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded, registry.List()) {
		t.Fatalf("reload differs:\n%+v\n%+v", reloaded, registry.List())
	}
	fileContent, _ := os.ReadFile(personalPath)
	if !strings.HasPrefix(string(fileContent), "# Managed by dbpad") || !strings.Contains(string(fileContent), "read_only: false") {
		t.Errorf("personal file:\n%s", fileContent)
	}

	if err := registry.Delete(second.ID); err != nil {
		t.Fatal(err)
	}
	if _, found := registry.ByID(second.ID); found {
		t.Error("deleted profile still found")
	}
	reloaded, _ = Load(sharedPath, personalPath)
	if !reflect.DeepEqual(reloaded, registry.List()) || len(reloaded) != 2 {
		t.Fatalf("after delete: %+v", reloaded)
	}
}

func TestRegistryNameUniquenessAcrossFiles(t *testing.T) {
	registry, _, _ := newTestRegistry(t)
	_, err := registry.Create(Input{Name: "shared clickhouse", Kind: core.KindClickHouse, Host: "h"})
	var validationError *ValidationError
	if !errors.As(err, &validationError) {
		t.Fatalf("want duplicate name error, got %v", err)
	}
	first, _ := registry.Create(Input{Name: "A", Kind: core.KindPostgres, Host: "h"})
	other, _ := registry.Create(Input{Name: "B", Kind: core.KindPostgres, Host: "h"})
	if _, err := registry.Update(other.ID, Input{Name: " a ", Kind: core.KindPostgres, Host: "h"}); !errors.As(err, &validationError) {
		t.Fatalf("want duplicate on update, got %v", err)
	}
	// Keeping its own name is fine.
	if _, err := registry.Update(first.ID, Input{Name: "a", Kind: core.KindPostgres, Host: "h2"}); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrySharedProfilesAreImmutable(t *testing.T) {
	registry, _, _ := newTestRegistry(t)
	valid := Input{Name: "x", Kind: core.KindPostgres, Host: "h"}
	if _, err := registry.Update("shared-ch", valid); !errors.Is(err, ErrSharedProfile) {
		t.Errorf("update shared: %v", err)
	}
	if err := registry.Delete("shared-ch"); !errors.Is(err, ErrSharedProfile) {
		t.Errorf("delete shared: %v", err)
	}
	if err := registry.Delete("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown: %v", err)
	}
}

func TestRegistryValidation(t *testing.T) {
	registry, _, _ := newTestRegistry(t)
	invalidInputs := map[string]Input{
		"no name":       {Kind: core.KindPostgres, Host: "h"},
		"bad kind":      {Name: "n", Kind: "mysql", Host: "h"},
		"no host":       {Name: "n", Kind: core.KindPostgres},
		"port high":     {Name: "n", Kind: core.KindPostgres, Host: "h", Port: 70000},
		"port negative": {Name: "n", Kind: core.KindPostgres, Host: "h", Port: -1},
		"bad protocol":  {Name: "n", Kind: core.KindClickHouse, Host: "h", Protocol: "grpc"},
	}
	for description, input := range invalidInputs {
		var validationError *ValidationError
		if _, err := registry.Create(input); !errors.As(err, &validationError) {
			t.Errorf("%s: want validation error, got %v", description, err)
		}
	}
}

func TestAtomicWriteLeavesNoTemporaryFiles(t *testing.T) {
	registry, _, personalPath := newTestRegistry(t)
	for _, name := range []string{"one", "two", "three"} {
		if _, err := registry.Create(Input{Name: name, Kind: core.KindPostgres, Host: "h"}); err != nil {
			t.Fatal(err)
		}
	}
	directoryEntries, _ := os.ReadDir(filepath.Dir(personalPath))
	for _, entry := range directoryEntries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Errorf("leftover temp file %s", entry.Name())
		}
	}
	fileInfo, err := os.Stat(personalPath)
	if err != nil || fileInfo.Mode().Perm() != 0o600 {
		t.Errorf("personal file mode %v err %v", fileInfo.Mode(), err)
	}
}

func TestFailedWriteKeepsMemoryUnchanged(t *testing.T) {
	directory := t.TempDir()
	registry, err := NewRegistry("", filepath.Join(directory, "profiles.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// A read-only directory makes the temp file creation fail.
	if err := os.Chmod(directory, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
	if _, err := registry.Create(Input{Name: "n", Kind: core.KindPostgres, Host: "h"}); err == nil {
		t.Fatal("expected write error")
	}
	if len(registry.List()) != 0 {
		t.Error("profile kept in memory after failed write")
	}
}
