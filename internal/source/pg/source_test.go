package pg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func testProfile(t *testing.T, readOnly bool) core.Profile {
	return core.Profile{ID: "pg-test", Name: "pg test", Kind: core.KindPostgres, Host: "127.0.0.1",
		Port: coretest.TestPort(t, "DBPAD_TEST_PG_PORT"), Database: "postgres", User: "dbpad", ReadOnly: readOnly}
}

func run(t *testing.T, source core.SQLSession, statement string, rowCap int, params map[string]any) (*coretest.CollectingSink, core.QuerySummary, error) {
	t.Helper()
	sink := &coretest.CollectingSink{}
	summary, err := source.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), SQL: statement, RowCap: rowCap, Params: params}, sink)
	return sink, summary, err
}

func TestTypesAreNormalized(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, summary, err := run(t, source, `select 1::int4 as small, 9007199254740993::int8 as big, 12345.678901234567890::numeric as amount,
		'2025-01-02 03:04:05+00'::timestamptz as moment, '{"a":[1,2]}'::jsonb as document, array[1,2,3] as numbers,
		'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'::uuid as identifier, '\xdeadbeef'::bytea as blob, null::text as nothing,
		'192.168.0.0/24'::cidr as network, interval '1 day 2 hours' as span, true as flag`, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.HasResultSet || summary.RowsReturned != 1 {
		t.Fatalf("summary %+v", summary)
	}
	sink.AssertJSONSafe(t)
	row := sink.ReceivedRows[0]
	expectations := map[int]any{0: int32(1), 1: "9007199254740993", 2: "12345.678901234567890",
		6: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", 7: `\xdeadbeef`, 8: nil, 11: true}
	for columnIndex, expected := range expectations {
		if row[columnIndex] != expected {
			t.Errorf("column %s: got %#v, want %#v", sink.ReceivedColumns[columnIndex].Name, row[columnIndex], expected)
		}
	}
	if moment, err := time.Parse(time.RFC3339Nano, row[3].(string)); err != nil || !moment.Equal(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("moment: got %v (%v)", row[3], err)
	}
	if sink.ReceivedColumns[2].Type != "numeric" || sink.ReceivedColumns[4].Type != "jsonb" {
		t.Errorf("column types %+v", sink.ReceivedColumns)
	}
	t.Logf("row: %#v", row)
}

func TestRowCapTruncatesAndStreamsInBatches(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, summary, err := run(t, source, "select generate_series(1, 1000000) as n", 1200, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Truncated || summary.RowsReturned != 1200 || len(sink.ReceivedRows) != 1200 {
		t.Fatalf("summary %+v, rows %d", summary, len(sink.ReceivedRows))
	}
	if sink.BatchCount != 3 {
		t.Fatalf("batches %d, want 3", sink.BatchCount)
	}
	// The pool must still be usable after cancelling at the cap.
	if _, _, err := run(t, source, "select 1", 10, nil); err != nil {
		t.Fatalf("pool unusable after truncation: %v", err)
	}
}

func TestExactCapIsNotTruncated(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	_, summary, err := run(t, source, "select generate_series(1, 5)", 5, nil)
	if err != nil || summary.Truncated || summary.RowsReturned != 5 {
		t.Fatalf("summary %+v err %v", summary, err)
	}
}

func TestStatementsWithoutResultSet(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	for _, statement := range []string{
		"drop table if exists dbpad_test_rows",
		"create table dbpad_test_rows (id int primary key, label text)",
		"do $$ begin perform 1; end $$",
	} {
		if _, _, err := run(t, source, statement, 10, nil); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	_, summary, err := run(t, source, "insert into dbpad_test_rows select g, 'x' from generate_series(1, 7) g", 10, nil)
	if err != nil || summary.HasResultSet || summary.RowsAffected != 7 {
		t.Fatalf("insert summary %+v err %v", summary, err)
	}
}

func TestNamedParametersAreBound(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, _, err := run(t, source, "select :label::text || '!' as greeting, :count::int + 1 as next, :label as again", 10,
		map[string]any{"label": "hi'; drop table x; --", "count": "41"})
	if err != nil {
		t.Fatal(err)
	}
	row := sink.ReceivedRows[0]
	if row[0] != "hi'; drop table x; --!" || row[1] != int32(42) {
		t.Fatalf("row %#v", row)
	}
	if _, _, err := run(t, source, "select :missing", 10, map[string]any{"other": 1}); err == nil {
		t.Fatal("expected an error for a missing parameter")
	}
}

func TestReadOnlyProfileBlocksWrites(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, true))
	_, _, err := run(t, source, "create table dbpad_should_not_exist (id int)", 10, nil)
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("expected a read-only error, got %v", err)
	}
}

func TestTransactionSpansRunsInOneTab(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	for _, statement := range []string{
		"drop table if exists dbpad_tx_rows",
		"create table dbpad_tx_rows (id int)",
		"begin",
		"insert into dbpad_tx_rows values (1)",
	} {
		if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, statement, 10, nil); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	// Another tab must not see the uncommitted row.
	otherTabSink, _, err := coretest.ManagerRun(t, manager, "tab-2", profile.ID, "select count(*) from dbpad_tx_rows", 10, nil)
	if err != nil || otherTabSink.ReceivedRows[0][0] != int64(0) {
		t.Fatalf("other tab sees %v (err %v)", otherTabSink.ReceivedRows, err)
	}
	// A capped select inside the transaction must not abort it.
	if _, summary, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select generate_series(1, 100000)", 10, nil); err != nil || !summary.Truncated {
		t.Fatalf("capped select in transaction: %+v %v", summary, err)
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "rollback", 10, nil); err != nil {
		t.Fatal(err)
	}
	countSink, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select count(*) from dbpad_tx_rows", 10, nil)
	if err != nil || countSink.ReceivedRows[0][0] != int64(0) {
		t.Fatalf("rollback did not undo the insert: %v (err %v)", countSink.ReceivedRows, err)
	}
}

func TestSessionSettingsSurviveTruncationAndCancel(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "set search_path = dbpad_marker, public", 10, nil); err != nil {
		t.Fatal(err)
	}
	if _, summary, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select generate_series(1, 1000000)", 5, nil); err != nil || !summary.Truncated {
		t.Fatalf("truncation: %+v %v", summary, err)
	}

	queryID := coretest.NextQueryID(t)
	finished := make(chan error, 1)
	startedAt := time.Now()
	go func() {
		_, err := manager.Run(context.Background(), "tab-1", profile.ID, "", core.QueryRequest{QueryID: queryID, SQL: "select pg_sleep(30)"}, &coretest.CollectingSink{})
		finished <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if err := manager.Cancel(context.Background(), queryID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if !errors.Is(err, core.ErrCancelled) {
			t.Fatalf("got %v, want ErrCancelled", err)
		}
		if elapsed := time.Since(startedAt); elapsed > 3*time.Second {
			t.Fatalf("cancel took %s", elapsed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("statement did not stop after cancel")
	}

	searchPathSink, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "show search_path", 10, nil)
	if err != nil || searchPathSink.ReceivedRows[0][0] != "dbpad_marker, public" {
		t.Fatalf("session lost its SET: %v (err %v)", searchPathSink.ReceivedRows, err)
	}
}

func TestSelectIntoRunsDirectly(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	if _, _, err := run(t, source, "drop table if exists dbpad_select_into", 10, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, source, "select 1 as id into dbpad_select_into", 10, nil); err != nil {
		t.Fatalf("select into: %v", err)
	}
}

func TestReadOnlyOverrideIsBlocked(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, true))
	for _, statement := range []string{
		"set default_transaction_read_only = off",
		"begin read write",
		"set session characteristics as transaction read write",
	} {
		if _, _, err := run(t, source, statement, 10, nil); !errors.Is(err, core.ErrReadOnlyOverride) {
			t.Fatalf("%s: got %v, want ErrReadOnlyOverride", statement, err)
		}
	}
}

func TestSummaryReportsOpenTransaction(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	expectations := []struct {
		statement         string
		wantErr           bool
		wantInTransaction bool
	}{
		{"select 1", false, false},
		{"begin", false, true},
		{"select 1", false, true},
		{"commit", false, false},
		{"begin", false, true},
		{"select 1/0", true, true},
		{"rollback", false, false},
	}
	for _, expectation := range expectations {
		_, summary, err := coretest.ManagerRun(t, manager, "tab-tx-flag", profile.ID, expectation.statement, 10, nil)
		if (err != nil) != expectation.wantErr {
			t.Fatalf("%s: unexpected error state: %v", expectation.statement, err)
		}
		if summary.InTransaction != expectation.wantInTransaction {
			t.Fatalf("%s: InTransaction = %v, want %v", expectation.statement, summary.InTransaction, expectation.wantInTransaction)
		}
	}
}
