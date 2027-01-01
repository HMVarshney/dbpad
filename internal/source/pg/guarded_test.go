package pg

import (
	"context"
	"errors"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func runGuardedStatement(t *testing.T, session core.SQLSession, statement string) (*coretest.CollectingSink, core.QuerySummary, error) {
	t.Helper()
	sink := &coretest.CollectingSink{}
	summary, err := session.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), SQL: statement, RowCap: 10,
		Guard: &core.QueryGuard{Timeout: 500 * time.Millisecond}}, sink)
	return sink, summary, err
}

func TestGuardedStatementRefusals(t *testing.T) {
	for _, statement := range []string{
		"", "select 1; select 2", "select 1; delete from example", "insert into example values (1)", "set role admin", "begin",
		"commit", "copy example to program 'id'", "explain analyze delete from example", "do $$ begin end $$", "call example()",
		"with gone as (delete from example returning *) select * from gone", "select * into copied from example",
		"select set_config('transaction_read_only', 'off', true)", `select "pg_terminate_backend"(1)`, "select DBLINK_exec('x', 'y')",
		`select U&"\0064blink"('x')`, "select query_to_xml('select 1', true, true, '')", "select pg_advisory_lock(1)",
	} {
		if _, err := guardedStatement(statement); !errors.Is(err, core.ErrGuardRefused) {
			t.Errorf("%q: got %v, want a refusal", statement, err)
		}
	}
	for _, statement := range []string{
		"select 1", "select 1;", "-- note\nselect 'a;b'", "with recent as (select 1) select * from recent", "values (1)", "table example", "show search_path",
	} {
		if _, err := guardedStatement(statement); err != nil {
			t.Errorf("%q: %v", statement, err)
		}
	}
}

func TestGuardedRunsOnWritableProfileCannotWrite(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	for _, statement := range []string{
		"drop table if exists guard_target", "create table guard_target (a int)",
		"create or replace function guard_write() returns int language sql volatile as 'insert into guard_target values (1) returning a'",
		// a function that hides set_config from the name check
		"create or replace function guard_unlock() returns text language plpgsql volatile as $$ begin return set_config('transaction_read_only', 'off', true); end $$",
	} {
		if _, _, err := run(t, session, statement, 10, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{"select guard_write()", "select guard_unlock(), guard_write()", "select guard_unlock()", "select guard_write()"} {
		if _, _, err := runGuardedStatement(t, session, statement); err == nil {
			t.Errorf("%q succeeded", statement)
		}
	}
	sink, _, err := run(t, session, "select count(*) from guard_target", 10, nil)
	if err != nil || sink.ReceivedRows[0][0] != int64(0) {
		t.Fatalf("rows written: %v (%v)", sink.ReceivedRows, err)
	}
	// the session itself is as writable as before
	if _, summary, err := run(t, session, "insert into guard_target values (1)", 10, nil); err != nil || summary.InTransaction {
		t.Fatalf("session after guarded runs: %+v %v", summary, err)
	}
}

func TestGuardedLimits(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	startedAt := time.Now()
	if _, _, err := runGuardedStatement(t, session, "select pg_sleep(10)"); !IsQueryCanceled(err) {
		t.Fatalf("slow statement: %v", err)
	}
	if elapsed := time.Since(startedAt); elapsed > 3*time.Second {
		t.Fatalf("stopped after %s", elapsed)
	}
	sink, summary, err := runGuardedStatement(t, session, "select generate_series(1, 1000)")
	if err != nil || !summary.Truncated || len(sink.ReceivedRows) != 10 || summary.InTransaction {
		t.Fatalf("row cap: %+v, %d rows, %v", summary, len(sink.ReceivedRows), err)
	}
	if sink, _, err := runGuardedStatement(t, session, "show transaction_read_only"); err != nil || sink.ReceivedRows[0][0] != "on" {
		t.Fatalf("show: %v %v", sink.ReceivedRows, err)
	}
}
