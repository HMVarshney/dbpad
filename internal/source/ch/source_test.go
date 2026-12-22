package ch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func testProfile(t *testing.T, readOnly bool) core.Profile {
	return core.Profile{ID: "ch-test", Name: "ch test", Kind: core.KindClickHouse, Host: "127.0.0.1",
		Port: coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT"), Database: "default", User: "default", ReadOnly: readOnly}
}

func run(t *testing.T, source core.SQLSession, statement string, rowCap int, params map[string]any) (*coretest.CollectingSink, core.QuerySummary, error) {
	t.Helper()
	sink := &coretest.CollectingSink{}
	summary, err := source.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), SQL: statement, RowCap: rowCap, Params: params}, sink)
	return sink, summary, err
}

func TestTypesAreNormalized(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, summary, err := run(t, source, `select
		toUInt8(1) as small, toUInt64(18446744073709551615) as huge, toInt128('-170141183460469231731687303715884105728') as wide,
		toDecimal64(12345.6789, 4) as amount, toDateTime64('2025-01-02 03:04:05.123', 3, 'UTC') as moment, toDate('2025-01-02') as day,
		[1, 2, 3] as numbers, map('a', 1, 'b', 2) as mapping, tuple(1, 'x') as pair, toNullable(NULL) as nothing,
		toNullable(toInt32(5)) as maybe, toUUID('a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11') as identifier,
		toIPv4('10.0.0.1') as address, toLowCardinality('lc') as category, CAST('b', 'Enum8(\'a\' = 1, \'b\' = 2)') as choice,
		nan as not_a_number, unhex('DEADBEEF') as blob`, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.HasResultSet || summary.RowsReturned != 1 {
		t.Fatalf("summary %+v", summary)
	}
	sink.AssertJSONSafe(t)
	row := sink.ReceivedRows[0]
	t.Logf("row: %#v", row)
	expectations := map[int]any{0: uint8(1), 5: "2025-01-02", 1: "18446744073709551615", 2: "-170141183460469231731687303715884105728",
		3: "12345.6789", 9: nil, 10: int32(5), 11: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", 12: "10.0.0.1", 13: "lc", 14: "b",
		15: "NaN", 16: `\xdeadbeef`}
	for columnIndex, expected := range expectations {
		if row[columnIndex] != expected {
			t.Errorf("column %s (%s): got %#v, want %#v", sink.ReceivedColumns[columnIndex].Name, sink.ReceivedColumns[columnIndex].Type, row[columnIndex], expected)
		}
	}
	if numbers, isSlice := row[6].([]any); !isSlice || len(numbers) != 3 || numbers[0] != uint8(1) {
		t.Errorf("Array(UInt8): got %#v", row[6])
	}
	if moment, err := time.Parse(time.RFC3339Nano, row[4].(string)); err != nil || !moment.Equal(time.Date(2025, 1, 2, 3, 4, 5, 123000000, time.UTC)) {
		t.Errorf("moment: got %v (%v)", row[4], err)
	}
}

func TestRowCapTruncatesAndStreamsInBatches(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, summary, err := run(t, source, "select number from numbers(10000000)", 1200, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Truncated || summary.RowsReturned != 1200 || len(sink.ReceivedRows) != 1200 || sink.BatchCount != 3 {
		t.Fatalf("summary %+v, rows %d, batches %d", summary, len(sink.ReceivedRows), sink.BatchCount)
	}
	if _, _, err := run(t, source, "select 1", 10, nil); err != nil {
		t.Fatalf("connection unusable after truncation: %v", err)
	}
}

func TestExactCapIsNotTruncated(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	_, summary, err := run(t, source, "select number from numbers(5)", 5, nil)
	if err != nil || summary.Truncated || summary.RowsReturned != 5 {
		t.Fatalf("summary %+v err %v", summary, err)
	}
}

func TestStatementsWithoutResultSet(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	for _, statement := range []string{
		"drop table if exists dbpad_test_rows",
		"create table dbpad_test_rows (id UInt32, label String) engine = MergeTree order by id",
		"insert into dbpad_test_rows select number, 'x' from numbers(7)",
	} {
		if _, summary, err := run(t, source, statement, 10, nil); err != nil || summary.HasResultSet {
			t.Fatalf("%s: summary %+v err %v", statement, summary, err)
		}
	}
	sink, _, err := run(t, source, "-- leading comment\n(select count() from dbpad_test_rows)", 10, nil)
	if err != nil || sink.ReceivedRows[0][0] != uint64(7) {
		t.Fatalf("count %v err %v", sink.ReceivedRows, err)
	}
}

func TestNativeParametersAreBound(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, _, err := run(t, source, "select concat({label:String}, '!') as greeting, {count:UInt32} + 1 as next", 10,
		map[string]any{"label": "hi'; drop table x; --", "count": "41"})
	if err != nil {
		t.Fatal(err)
	}
	row := sink.ReceivedRows[0]
	if row[0] != "hi'; drop table x; --!" || row[1] != uint64(42) {
		t.Fatalf("row %#v", row)
	}
	if _, _, err := run(t, source, "select {missing:UInt8}", 10, map[string]any{"other": 1}); err == nil {
		t.Fatal("expected an error for a missing parameter")
	}
}

func TestReadOnlyProfileBlocksWrites(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, true))
	_, _, err := run(t, source, "create table dbpad_should_not_exist (id UInt8) engine = Memory", 10, nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "readonly") {
		t.Fatalf("expected a readonly error, got %v", err)
	}
	// Reads still work, including the row-cap settings readonly=2 allows.
	if _, summary, err := run(t, source, "select number from numbers(100)", 10, nil); err != nil || !summary.Truncated {
		t.Fatalf("read on read-only profile: summary %+v err %v", summary, err)
	}
}

func TestSessionKeepsSettingsAndTemporaryTables(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	for _, statement := range []string{
		"set max_threads = 3",
		"create temporary table dbpad_temp (id UInt8)",
		"insert into dbpad_temp values (7)",
	} {
		if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, statement, 10, nil); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if _, summary, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select number from numbers(10000000)", 5, nil); err != nil || !summary.Truncated {
		t.Fatalf("truncation: %+v %v", summary, err)
	}
	settingSink, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select getSetting('max_threads'), (select id from dbpad_temp)", 10, nil)
	if err != nil || fmt.Sprint(settingSink.ReceivedRows[0][0]) != "3" || settingSink.ReceivedRows[0][1] != uint8(7) {
		t.Fatalf("session state lost: %#v (err %v)", settingSink.ReceivedRows, err)
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab-2", profile.ID, "select * from dbpad_temp", 10, nil); err == nil {
		t.Fatal("another tab can see this tab's temporary table")
	}
}

func TestCancelStopsServerQueryAndKeepsSession(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "create temporary table dbpad_temp (id UInt8)", 10, nil); err != nil {
		t.Fatal(err)
	}

	queryID := coretest.NextQueryID(t)
	finished := make(chan error, 1)
	go func() {
		_, err := manager.Run(context.Background(), "tab-1", profile.ID, "", core.QueryRequest{QueryID: queryID,
			SQL: "select sleepEachRow(1) from numbers(30) settings max_block_size = 1"}, &coretest.CollectingSink{})
		finished <- err
	}()
	time.Sleep(1500 * time.Millisecond)
	if err := manager.Cancel(context.Background(), queryID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if !errors.Is(err, core.ErrCancelled) || errors.Is(err, core.ErrSessionLost) {
			t.Fatalf("got %v, want ErrCancelled without session loss", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("statement did not stop after cancel")
	}

	processSink, _, err := coretest.ManagerRun(t, manager, "tab-2", profile.ID, "select count() from system.processes where query_id = {query_id:String}", 10, map[string]any{"query_id": queryID})
	if err != nil || processSink.ReceivedRows[0][0] != uint64(0) {
		t.Fatalf("query still on the server: %v (err %v)", processSink.ReceivedRows, err)
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select count() from dbpad_temp", 10, nil); err != nil {
		t.Fatalf("session lost after cancel: %v", err)
	}
}

func TestReadOnlyCannotBeOverriddenPerQuery(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, true))
	for _, statement := range []string{
		"create table dbpad_should_not_exist (id UInt8) engine = Memory settings readonly = 0",
		"set readonly = 0",
	} {
		if _, _, err := run(t, source, statement, 10, nil); !errors.Is(err, core.ErrReadOnlyOverride) {
			t.Fatalf("%s: got %v, want ErrReadOnlyOverride", statement, err)
		}
	}
}

func TestSessionSurvivesQueryErrors(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "create temporary table dbpad_temp (id UInt8)", 10, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select * from no_such_table_anywhere", 10, nil); err == nil {
		t.Fatal("expected an error")
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select count() from dbpad_temp", 10, nil); err != nil {
		t.Fatalf("session lost after a query error: %v", err)
	}
}

func TestNativeProtocolReportsSessionReset(t *testing.T) {
	profile := testProfile(t, false)
	profile.Protocol = "native"
	profile.Port = coretest.TestPort(t, "DBPAD_TEST_CH_PORT")
	manager := coretest.NewManager(t, Open, profile)
	_, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select * from no_such_table_anywhere", 10, nil)
	if !errors.Is(err, core.ErrSessionLost) {
		t.Fatalf("got %v, want ErrSessionLost on native", err)
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab-1", profile.ID, "select 1", 10, nil); err != nil {
		t.Fatalf("fresh session after reset: %v", err)
	}
}

// A NULL in these columns used to panic and end the app.
func TestNullsInNullableColumns(t *testing.T) {
	source := coretest.MustOpenSession(t, Open, testProfile(t, false))
	nullableTypes := []string{"DateTime", "DateTime('UTC')", "DateTime64(3)", "Date", "Date32", "Decimal(18, 4)", "UUID", "IPv4", "IPv6", "String",
		"Int64", "UInt128", "Int256", "Float32", "Float64", "Bool", "Enum8('a' = 1)", "FixedString(4)"}
	columns := []string{}
	for _, nullableType := range nullableTypes {
		columns = append(columns, fmt.Sprintf("CAST(NULL AS Nullable(%s))", nullableType))
	}
	columns = append(columns, "CAST([NULL] AS Array(Nullable(DateTime)))", "CAST(map('a', NULL) AS Map(String, Nullable(DateTime)))",
		"CAST(tuple(NULL) AS Tuple(Nullable(DateTime)))", "CAST(NULL AS LowCardinality(Nullable(String)))")
	sink, _, err := run(t, source, "select "+strings.Join(columns, ", "), 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	sink.AssertJSONSafe(t)
	for columnIndex, nullableType := range nullableTypes {
		if value := sink.ReceivedRows[0][columnIndex]; value != nil {
			t.Errorf("%s: got %#v, want nil", nullableType, value)
		}
	}
	sink, _, err = run(t, source, "select toNullable(toDateTime('2025-01-02 03:04:05', 'UTC')) as a, toDateTime('2025-01-02 03:04:05', 'UTC') as b", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if row := sink.ReceivedRows[0]; row[0] != row[1] {
		t.Errorf("nullable time %v differs from plain time %v", row[0], row[1])
	}
}
