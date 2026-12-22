package dump

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core/coretest"
	"dbpad/internal/jobs"
	"dbpad/internal/tools"
)

// The local throwaway server is Postgres 16; its own client tools make dumps
// the server can restore (a 17 pg_dump writes a 17-only SET).
const testToolsDirectory = "/opt/homebrew/opt/postgresql@16/bin"

type fixture struct {
	t     *testing.T
	port  int
	tools tools.Set
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	found := tools.Discover(context.Background(), testToolsDirectory)
	if found.Psql == nil || found.PgDump == nil || found.PgRestore == nil {
		t.Skip("postgresql@16 client tools not installed")
	}
	return fixture{t: t, port: port, tools: found}
}

func (fix fixture) target(database string) Target {
	return Target{Host: "127.0.0.1", Port: fix.port, User: "dbpad", Database: database}
}

func (fix fixture) connect(database string) *pgx.Conn {
	fix.t.Helper()
	connection, err := pgx.Connect(context.Background(), fmt.Sprintf("postgres://dbpad@127.0.0.1:%d/%s?sslmode=disable", fix.port, database))
	if err != nil {
		fix.t.Fatal(err)
	}
	fix.t.Cleanup(func() { _ = connection.Close(context.Background()) })
	return connection
}

func (fix fixture) freshDatabase(name string) {
	fix.t.Helper()
	admin := fix.connect("postgres")
	ctx := context.Background()
	_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		fix.t.Fatal(err)
	}
	fix.t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})
}

func (fix fixture) writeDump(content string) string {
	path := filepath.Join(fix.t.TempDir(), "dump.sql")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		fix.t.Fatal(err)
	}
	return path
}

// count returns the rows of a table, or -1 when it does not exist.
func (fix fixture) count(database string, table string) int {
	var rowCount int
	if err := fix.connect(database).QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&rowCount); err != nil {
		return -1
	}
	return rowCount
}

func runRestore(spec RestoreSpec) (jobs.Result, *jobs.Job) {
	registry := jobs.NewRegistry()
	job := registry.Start("restore", "test", spec.Run)
	job.Wait()
	return *job.Snapshot(0).Result, job
}

func (fix fixture) restoreSpec(database string, dumpPath string) RestoreSpec {
	return RestoreSpec{Tools: fix.tools, Format: FormatPlain, FilePath: dumpPath, Target: fix.target(database), StopOnError: true, SingleTransaction: true}
}

func TestRestorePlainDumpReportsProgress(t *testing.T) {
	fix := newFixture(t)
	fix.freshDatabase("dbpad_dump_plain")
	var dump strings.Builder
	dump.WriteString("CREATE TABLE items (id int, label text);\nCOPY items (id, label) FROM stdin;\n")
	for rowNumber := 0; rowNumber < 400000; rowNumber++ {
		fmt.Fprintf(&dump, "%d\tlabel %d\n", rowNumber, rowNumber)
	}
	dump.WriteString("\\.\n")
	dumpPath := fix.writeDump(dump.String())

	registry := jobs.NewRegistry()
	spec := fix.restoreSpec("dbpad_dump_plain", dumpPath)
	job := registry.Start("restore", "test", spec.Run)
	distinctProgress := map[int64]bool{}
	for {
		snapshot := job.Snapshot(0)
		if snapshot.Progress.BytesDone > 0 && snapshot.Progress.BytesDone < snapshot.Progress.BytesTotal {
			distinctProgress[snapshot.Progress.BytesDone] = true
		}
		if snapshot.Result != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	snapshot := job.Snapshot(0)
	if snapshot.Result.ExitCode != 0 || snapshot.Result.Errors != 0 {
		t.Fatalf("result %+v log %v", snapshot.Result, snapshot.NewLines)
	}
	if snapshot.Progress.BytesDone != snapshot.Progress.BytesTotal || snapshot.Progress.BytesTotal == 0 {
		t.Fatalf("final progress %+v", snapshot.Progress)
	}
	if len(distinctProgress) < 2 {
		t.Fatalf("progress did not move in steps: %d distinct partial values", len(distinctProgress))
	}
	if rowCount := fix.count("dbpad_dump_plain", "items"); rowCount != 400000 {
		t.Fatalf("rows %d", rowCount)
	}
}

func TestSingleTransactionRollsBackOnError(t *testing.T) {
	fix := newFixture(t)
	fix.freshDatabase("dbpad_dump_tx")
	dumpPath := fix.writeDump("CREATE TABLE kept (id int);\nINSERT INTO kept VALUES (1);\nSELECT * FROM missing_table;\nCREATE TABLE after_error (id int);\n")
	result, _ := runRestore(fix.restoreSpec("dbpad_dump_tx", dumpPath))
	if result.ExitCode == 0 || result.Errors == 0 || !result.RolledBack {
		t.Fatalf("result %+v", result)
	}
	if fix.count("dbpad_dump_tx", "kept") != -1 {
		t.Fatal("the failed single-transaction restore must leave nothing behind")
	}
}

func TestStopOnErrorOnAndOff(t *testing.T) {
	fix := newFixture(t)
	dumpContent := "CREATE TABLE first_table (id int);\nSELECT * FROM missing_table;\nCREATE TABLE second_table (id int);\n"
	for _, stopOnError := range []bool{true, false} {
		database := fmt.Sprintf("dbpad_dump_stop_%v", stopOnError)
		fix.freshDatabase(database)
		spec := fix.restoreSpec(database, fix.writeDump(dumpContent))
		spec.SingleTransaction, spec.StopOnError = false, stopOnError
		result, _ := runRestore(spec)
		secondExists := fix.count(database, "second_table") == 0
		if stopOnError {
			if result.ExitCode == 0 || secondExists {
				t.Fatalf("stop on error: %+v second=%v", result, secondExists)
			}
		} else if result.ExitCode != 0 || !secondExists || result.Errors != 1 {
			t.Fatalf("continue on error: %+v second=%v", result, secondExists)
		}
	}
}

func TestSingleTransactionForcesStopOnError(t *testing.T) {
	fix := newFixture(t)
	spec := fix.restoreSpec("x", "y")
	spec.StopOnError = false
	_, arguments := spec.Command()
	if !strings.Contains(strings.Join(arguments, " "), "ON_ERROR_STOP=1") {
		t.Fatalf("args %v", arguments)
	}
}

func (fix fixture) restoreBackends() int {
	var backendCount int
	err := fix.connect("postgres").QueryRow(context.Background(), "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'dbpad-restore'").Scan(&backendCount)
	if err != nil {
		fix.t.Fatal(err)
	}
	return backendCount
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestCancelMidRestoreRollsBack(t *testing.T) {
	for _, stopOnError := range []bool{true, false} {
		t.Run(fmt.Sprintf("stopOnError=%v", stopOnError), func(t *testing.T) {
			fix := newFixture(t)
			fix.freshDatabase("dbpad_dump_cancel")
			dumpPath := fix.writeDump("CREATE TABLE half_done (id int);\nINSERT INTO half_done VALUES (1);\nSELECT pg_sleep(30);\nINSERT INTO half_done VALUES (2);\n")
			registry := jobs.NewRegistry()
			spec := fix.restoreSpec("dbpad_dump_cancel", dumpPath)
			spec.StopOnError = stopOnError
			job := registry.Start("restore", "test", spec.Run)
			waitFor(t, "restore backend", func() bool { return fix.restoreBackends() > 0 })
			time.Sleep(500 * time.Millisecond)
			cancelledAt := time.Now()
			job.Cancel()
			job.Wait()
			if time.Since(cancelledAt) > 9*time.Second {
				t.Fatalf("cancel took %v", time.Since(cancelledAt))
			}
			result := *job.Snapshot(0).Result
			if !result.Cancelled || !result.RolledBack {
				t.Fatalf("result %+v", result)
			}
			waitFor(t, "backend gone", func() bool { return fix.restoreBackends() == 0 })
			if fix.count("dbpad_dump_cancel", "half_done") != -1 {
				t.Fatal("cancelled single-transaction restore must leave nothing behind")
			}
		})
	}
}

func TestPasswordIsNeverInArguments(t *testing.T) {
	fix := newFixture(t)
	target := fix.target("db")
	target.Password = "s3cret-password"
	restore := RestoreSpec{Tools: fix.tools, Format: FormatPlain, Target: target}
	_, restoreArguments := restore.Command()
	_, exportArguments := ExportSpec{PgDump: *fix.tools.PgDump, Target: target, Content: "all", Format: "plain"}.Command()
	for _, arguments := range [][]string{restoreArguments, exportArguments} {
		if strings.Contains(strings.Join(arguments, " "), "s3cret") {
			t.Fatalf("password in argv: %v", arguments)
		}
	}
	environment := Environment([]string{"PATH=/bin", "PGSERVICE=evil", "PGOPTIONS=-c x", "HOME=/h"}, target, "dbpad-restore")
	joined := strings.Join(environment, "\n")
	if strings.Contains(joined, "PGSERVICE") || strings.Contains(joined, "PGOPTIONS") || !strings.Contains(joined, "PGPASSWORD=s3cret-password") ||
		!strings.Contains(joined, "PGSSLMODE=prefer") || !strings.Contains(joined, "PGAPPNAME=dbpad-restore") || !strings.Contains(joined, "PATH=/bin") {
		t.Fatalf("environment %v", environment)
	}
	target.TLS = true
	if !strings.Contains(strings.Join(Environment(nil, target, "x"), "\n"), "PGSSLMODE=require") {
		t.Fatal("TLS must require SSL")
	}
}

func TestDatabaseNameCannotBeReadAsConnectionString(t *testing.T) {
	for database, want := range map[string]string{
		"plain_db": "plain_db", "a=b": "dbname='a=b'", "x y": "dbname='x y'", "postgresql://evil/db": "dbname='postgresql://evil/db'", "-oops": "dbname='-oops'",
	} {
		if got := databaseArgument(database); got != want {
			t.Errorf("%q → %q, want %q", database, got, want)
		}
	}
}

func TestExportRoundTrip(t *testing.T) {
	fix := newFixture(t)
	fix.freshDatabase("dbpad_dump_source")
	source := fix.connect("dbpad_dump_source")
	for _, statement := range []string{
		`CREATE TABLE "Mixed*Case" (id int, note text)`,
		`INSERT INTO "Mixed*Case" SELECT g, 'n' || g FROM generate_series(1, 50) g`,
		`CREATE TABLE plain_rows (id int)`,
		`INSERT INTO plain_rows SELECT generate_series(1, 7)`,
		`CREATE SCHEMA extra`,
		`CREATE TABLE extra.other (id int)`,
		`INSERT INTO extra.other VALUES (1)`,
	} {
		if _, err := source.Exec(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	outputDirectory := t.TempDir()
	cases := []struct {
		name       string
		spec       ExportSpec
		format     Format
		wantTables map[string]int
	}{
		{"database plain", ExportSpec{Content: "all", Format: "plain", NoOwner: true, NoPrivileges: true}, FormatPlain,
			map[string]int{`"Mixed*Case"`: 50, "plain_rows": 7, "extra.other": 1}},
		{"database custom", ExportSpec{Content: "all", Format: "custom", NoOwner: true, NoPrivileges: true}, FormatCustom,
			map[string]int{`"Mixed*Case"`: 50, "plain_rows": 7, "extra.other": 1}},
		{"one tricky table", ExportSpec{Content: "all", Format: "plain", Tables: []TableRef{{Schema: "public", Name: "Mixed*Case"}}}, FormatPlain,
			map[string]int{`"Mixed*Case"`: 50, "plain_rows": -1}},
		{"one schema", ExportSpec{Content: "all", Format: "plain", Schemas: []string{"extra"}}, FormatPlain,
			map[string]int{"extra.other": 1, "plain_rows": -1}},
		{"schema without data", ExportSpec{Content: "schema", Format: "plain", NoOwner: true}, FormatPlain,
			map[string]int{"plain_rows": 0}},
	}
	for caseIndex, testCase := range cases {
		testCase.spec.PgDump = *fix.tools.PgDump
		testCase.spec.Target = fix.target("dbpad_dump_source")
		testCase.spec.OutputPath = filepath.Join(outputDirectory, fmt.Sprintf("out%d.dump", caseIndex))
		registry := jobs.NewRegistry()
		job := registry.Start("export", "test", testCase.spec.Run)
		job.Wait()
		result := *job.Snapshot(0).Result
		if result.ExitCode != 0 || result.Message != "" {
			t.Fatalf("%s: %+v %v", testCase.name, result, job.Snapshot(0).NewLines)
		}
		if _, err := os.Stat(testCase.spec.OutputPath + ".dbpad-partial"); err == nil {
			t.Fatalf("%s: partial file left behind", testCase.name)
		}
		detected, err := DetectFormat(testCase.spec.OutputPath)
		if err != nil || detected != testCase.format {
			t.Fatalf("%s: format %q %v", testCase.name, detected, err)
		}
		targetName := fmt.Sprintf("dbpad_dump_copy%d", caseIndex)
		fix.freshDatabase(targetName)
		restore := RestoreSpec{Tools: fix.tools, Format: detected, FilePath: testCase.spec.OutputPath, Target: fix.target(targetName), StopOnError: true, SingleTransaction: true}
		restoreResult, restoreJob := runRestore(restore)
		if restoreResult.ExitCode != 0 {
			t.Fatalf("%s: restore %+v %v", testCase.name, restoreResult, restoreJob.Snapshot(0).NewLines)
		}
		for table, wantRows := range testCase.wantTables {
			if gotRows := fix.count(targetName, table); gotRows != wantRows {
				t.Errorf("%s: %s has %d rows, want %d", testCase.name, table, gotRows, wantRows)
			}
		}
	}
}

// The automatically chosen client is the newest one (Homebrew libpq 17.x),
// and its pg_dump can export from the older 16 server.
func TestNewestPgDumpExportsFromOlderServer(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	found := tools.Discover(context.Background(), "")
	if found.PgDump == nil || found.PgDump.Major == "16" || found.PgDump.Major == "15" {
		t.Skipf("no pg_dump newer than the 16 server here: %+v", found.PgDump)
	}
	fix := fixture{t: t, port: port, tools: found}
	fix.freshDatabase("dbpad_dump_newest")
	if _, err := fix.connect("dbpad_dump_newest").Exec(context.Background(), "CREATE TABLE t (id int); INSERT INTO t VALUES (1),(2)"); err != nil {
		t.Fatal(err)
	}
	if err := tools.CheckDumpVersion(*found.PgDump, 160009); err != nil {
		t.Fatal(err)
	}
	spec := ExportSpec{PgDump: *found.PgDump, Target: fix.target("dbpad_dump_newest"), Content: "all", Format: "plain", NoOwner: true, NoPrivileges: true,
		OutputPath: filepath.Join(t.TempDir(), "new.sql")}
	registry := jobs.NewRegistry()
	job := registry.Start("export", "test", spec.Run)
	job.Wait()
	if result := job.Snapshot(0).Result; result.ExitCode != 0 || result.Message != "" {
		t.Fatalf("%+v %v", result, job.Snapshot(0).NewLines)
	}
	content, err := os.ReadFile(spec.OutputPath)
	if err != nil || !strings.Contains(string(content), "Dumped by pg_dump version "+found.PgDump.Major) {
		t.Fatalf("unexpected dump header: %v", err)
	}
}

func TestExportFailureLeavesNoFile(t *testing.T) {
	fix := newFixture(t)
	spec := ExportSpec{PgDump: *fix.tools.PgDump, Target: fix.target("no_such_database_dbpad"), Content: "all", Format: "plain",
		OutputPath: filepath.Join(t.TempDir(), "never.sql")}
	registry := jobs.NewRegistry()
	job := registry.Start("export", "test", spec.Run)
	job.Wait()
	result := *job.Snapshot(0).Result
	if result.ExitCode == 0 || result.Message == "" {
		t.Fatalf("result %+v", result)
	}
	for _, path := range []string{spec.OutputPath, spec.OutputPath + ".dbpad-partial"} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("%s must not exist", path)
		}
	}
}

func TestDetectFormat(t *testing.T) {
	directory := t.TempDir()
	custom := filepath.Join(directory, "a.dump")
	_ = os.WriteFile(custom, []byte("PGDMP\x01\x0e"), 0o600)
	plain := filepath.Join(directory, "a.sql")
	_ = os.WriteFile(plain, []byte("SET x = 1;\n"), 0o600)
	for path, want := range map[string]Format{custom: FormatCustom, plain: FormatPlain} {
		if got, err := DetectFormat(path); err != nil || got != want {
			t.Errorf("%s → %q %v", path, got, err)
		}
	}
	if _, err := DetectFormat(directory); err == nil {
		t.Error("a folder without toc.dat must be refused")
	}
}
