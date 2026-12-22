package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeFakeTool(t *testing.T, directory string, program string, versionLine string) {
	t.Helper()
	script := "#!/bin/sh\necho '" + versionLine + "'\n"
	if err := os.WriteFile(filepath.Join(directory, program), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestParseVersion(t *testing.T) {
	cases := []struct {
		output string
		major  string
		order  int
	}{
		{"pg_dump (PostgreSQL) 16.9 (Homebrew)", "16", 1600},
		{"psql (PostgreSQL) 17.5", "17", 1700},
		{"pg_dump (PostgreSQL) 9.6.24", "9.6", 906},
		{"pg_restore (PostgreSQL) 18beta1", "18", 1800},
	}
	for _, testCase := range cases {
		_, major, order, err := ParseVersion(testCase.output)
		if err != nil || major != testCase.major || order != testCase.order {
			t.Errorf("%q → %q %d %v", testCase.output, major, order, err)
		}
	}
}

func TestDiscoverUsesConfiguredDirectoryAndReportsVersions(t *testing.T) {
	directory := t.TempDir()
	writeFakeTool(t, directory, "psql", "psql (PostgreSQL) 15.4")
	writeFakeTool(t, directory, "pg_dump", "pg_dump (PostgreSQL) 15.4 (Fake)")
	found := Discover(context.Background(), directory)
	if found.Psql == nil || found.Psql.Major != "15" || found.Psql.Path != filepath.Join(directory, "psql") {
		t.Fatalf("psql: %+v", found.Psql)
	}
	if found.PgDump == nil || found.PgDump.Version != "15.4" {
		t.Fatalf("pg_dump: %+v", found.PgDump)
	}
	if found.PgRestore != nil {
		t.Fatalf("pg_restore must be missing, got %+v", found.PgRestore)
	}
	if found.BinDir != directory {
		t.Fatalf("binDir %q", found.BinDir)
	}
}

func TestDumpVersionMismatchIsRefused(t *testing.T) {
	directory := t.TempDir()
	writeFakeTool(t, directory, "pg_dump", "pg_dump (PostgreSQL) 16.9")
	pgDump := Find(context.Background(), "pg_dump", directory)
	err := CheckDumpVersion(*pgDump, 170009)
	want := "pg_dump 16 can't dump a Postgres 17 server. Install Postgres 17 client tools (e.g. `brew install postgresql@17`) or set the binaries folder in Settings."
	if err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
	if err := CheckDumpVersion(*pgDump, 160004); err != nil {
		t.Fatalf("same major must pass: %v", err)
	}
	if err := CheckDumpVersion(*pgDump, 140010); err != nil {
		t.Fatalf("newer pg_dump must pass: %v", err)
	}
}

func TestPsqlOlderThanServer(t *testing.T) {
	psql := Tool{Major: "14", order: 1400}
	if !psql.OlderThanServer(160000) || psql.OlderThanServer(140005) {
		t.Fatal("comparison wrong")
	}
}

// On a Mac with Homebrew libpq 17.5 and postgresql@16, the newer client must be chosen.
func TestDiscoverPrefersNewestInstall(t *testing.T) {
	if _, err := os.Stat("/opt/homebrew/opt/libpq/bin/pg_dump"); err != nil {
		t.Skip("no Homebrew libpq here")
	}
	found := Discover(context.Background(), "")
	if found.PgDump == nil || found.Psql == nil || found.PgRestore == nil {
		t.Fatalf("missing tools: %+v", found)
	}
	if found.PgDump.Major != "17" || found.Psql.Major != "17" {
		t.Fatalf("expected the 17.x client, got psql %s pg_dump %s", found.Psql.Version, found.PgDump.Version)
	}
	if len(found.Candidates) < 2 {
		t.Fatalf("candidates %+v", found.Candidates)
	}
}
