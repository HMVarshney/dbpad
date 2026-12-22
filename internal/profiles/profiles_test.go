package profiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, directory string, name string, content string) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadMergesAndDefaultsProdToReadOnly(t *testing.T) {
	directory := t.TempDir()
	sharedPath := writeFile(t, directory, "shared.yaml", `
profiles:
  - id: ch-prod
    name: ClickHouse prod
    kind: clickhouse
    host: ch.internal
    prod: true
  - id: pg-prod-writable
    name: Postgres prod (writable)
    kind: postgres
    host: pg.internal
    prod: true
    read_only: false
`)
	personalPath := writeFile(t, directory, "personal.yaml", `
profiles:
  - id: pg-local
    kind: postgres
    host: localhost
`)
	loadedProfiles, err := Load(sharedPath, personalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedProfiles) != 3 {
		t.Fatalf("got %d profiles", len(loadedProfiles))
	}
	byID := map[string]bool{}
	for _, profile := range loadedProfiles {
		byID[profile.ID] = profile.ReadOnly
	}
	if !byID["ch-prod"] || byID["pg-prod-writable"] || byID["pg-local"] {
		t.Fatalf("read-only flags %v", byID)
	}
	if loadedProfiles[0].Name != "ClickHouse prod" || loadedProfiles[0].Origin != "shared" {
		t.Fatalf("first profile %+v", loadedProfiles[0])
	}
}

func TestLoadRejectsDuplicatesAndBadKinds(t *testing.T) {
	directory := t.TempDir()
	sharedPath := writeFile(t, directory, "shared.yaml", "profiles:\n  - {id: a, kind: postgres, host: h}\n")
	personalPath := writeFile(t, directory, "personal.yaml", "profiles:\n  - {id: a, kind: postgres, host: h}\n")
	if _, err := Load(sharedPath, personalPath); err == nil || !strings.Contains(err.Error(), "both") {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	badPath := writeFile(t, directory, "bad.yaml", "profiles:\n  - {id: b, kind: mysql, host: h}\n")
	if _, err := Load(badPath, ""); err == nil || !strings.Contains(err.Error(), "unsupported kind") {
		t.Fatalf("expected kind error, got %v", err)
	}
	if loadedProfiles, err := Load(filepath.Join(directory, "missing.yaml"), ""); err != nil || len(loadedProfiles) != 0 {
		t.Fatalf("missing file: %v %v", loadedProfiles, err)
	}
}
