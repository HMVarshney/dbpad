package dump

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core/coretest"
	"dbpad/internal/jobs"
	"dbpad/internal/tools"
)

// TestRealDump restores a real pg_dump file into a throwaway local database.
// Opt-in: DBPAD_REAL_DUMP=<path>. It prints counts and timings only, never
// dump content or log lines other than a SET-statement error.
func TestRealDump(t *testing.T) {
	dumpPath := os.Getenv("DBPAD_REAL_DUMP")
	if dumpPath == "" {
		t.Skip("DBPAD_REAL_DUMP not set")
	}
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	found := tools.Discover(context.Background(), "")
	fix := fixture{t: t, port: port, tools: found}
	t.Logf("psql %s at %s", found.Psql.Version, found.Psql.Path)
	info, _ := os.Stat(dumpPath)

	run := func(label string, singleTransaction bool, stopOnError bool) (*jobs.Job, time.Duration) {
		fix.freshDatabase("dbpad_import_test")
		spec := RestoreSpec{Tools: found, Format: FormatPlain, FilePath: dumpPath, Target: fix.target("dbpad_import_test"),
			SingleTransaction: singleTransaction, StopOnError: stopOnError}
		registry := jobs.NewRegistry()
		startedAt := time.Now()
		job := registry.Start("restore", label, spec.Run)
		distinct := map[int]bool{}
		lastPercent, maxStall := -1, time.Duration(0)
		lastMove := time.Now()
		for {
			snapshot := job.Snapshot(0)
			if snapshot.Progress.BytesTotal > 0 {
				percent := int(snapshot.Progress.BytesDone * 100 / snapshot.Progress.BytesTotal)
				distinct[percent] = true
				if percent != lastPercent {
					if stall := time.Since(lastMove); stall > maxStall {
						maxStall = stall
					}
					lastPercent, lastMove = percent, time.Now()
				}
			}
			if snapshot.Result != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		elapsed := time.Since(startedAt)
		snapshot := job.Snapshot(0)
		t.Logf("%s: exit=%d errors=%d cancelled=%v wall=%v size=%dMB progress: %d distinct whole percents, longest stall %v, bytes %d/%d",
			label, snapshot.Result.ExitCode, snapshot.Result.Errors, snapshot.Result.Cancelled, elapsed.Round(time.Millisecond),
			info.Size()>>20, len(distinct), maxStall.Round(time.Millisecond), snapshot.Progress.BytesDone, snapshot.Progress.BytesTotal)
		return job, elapsed
	}

	failFast, _ := run("stop-on-error ON + single transaction ON", true, true)
	for _, line := range failFast.Snapshot(0).NewLines {
		if strings.Contains(line, "transaction_timeout") && IsErrorLine(line) {
			t.Logf("first error line shown to the user: %s", line)
			break
		}
	}

	completed, _ := run("stop-on-error OFF + single transaction OFF", false, false)
	_ = completed
	connection := fix.connect("dbpad_import_test")
	rows, err := connection.Query(context.Background(), "SELECT schemaname, relname FROM pg_stat_user_tables")
	if err != nil {
		t.Fatal(err)
	}
	type tableName struct{ schema, name string }
	var names []tableName
	for rows.Next() {
		var name tableName
		_ = rows.Scan(&name.schema, &name.name)
		names = append(names, name)
	}
	rows.Close()
	totalRows, nonEmptyTables := 0, 0
	for _, name := range names {
		var rowCount int
		quoted := `"` + name.schema + `"."` + name.name + `"`
		if err := connection.QueryRow(context.Background(), "SELECT count(*) FROM "+quoted).Scan(&rowCount); err == nil {
			totalRows += rowCount
			if rowCount > 0 {
				nonEmptyTables++
			}
		}
	}
	t.Logf("restored database: %d tables, %d with rows, %d rows total", len(names), nonEmptyTables, totalRows)
}
