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

func guardedRequest(statement string) core.QueryRequest {
	return core.QueryRequest{SQL: statement, RowCap: 10, Guard: &core.QueryGuard{Timeout: time.Second, MaxRowsToRead: 1000}}
}

func runGuardedStatement(t *testing.T, session core.SQLSession, statement string) (*coretest.CollectingSink, core.QuerySummary, error) {
	t.Helper()
	sink := &coretest.CollectingSink{}
	request := guardedRequest(statement)
	request.QueryID = coretest.NextQueryID(t)
	summary, err := session.Query(context.Background(), request, sink)
	return sink, summary, err
}

func TestGuardedRefusals(t *testing.T) {
	for _, statement := range []string{
		"", "select 1; select 2", "insert into example values (1)", "set readonly = 0", "drop table example", "system flush logs", "kill query where 1",
		"select 1 settings max_rows_to_read = 0", "select 1 SETTINGS `readonly` = 0", "select 1 # note\nsettings max_rows_to_read = 0",
		"select $$ ' $$ settings max_rows_to_read = 0 -- '", "select $tag$ ' $tag$ settings max_rows_to_read = 0 -- '",
		"select /* /* */ ' */ */ 1 settings max_rows_to_read = 0 -- '", "select 1 into outfile 'x'",
		"select * from url('http://example.com', 'TSV', 'a String')", "select * from `url`('http://example.com')", `select * from "url" ('http://example.com')`,
		"select * from url/**/('http://example.com')", "select * from url -- note\n ('http://example.com')", "select * from remote('example.com', system.one)",
		"select * from s3('https://example.com/x')", "select * from icebergS3('https://example.com/x')", "select file('x')", "describe url('http://example.com')",
		"select * from `ur\\x6c`('http://example.com')", "select * from \"ur\\x6c\"('http://example.com')", "select * from “url”('http://example.com')",
		"select * from url\u00a0('http://example.com')", "select * from url\u200b('http://example.com')", "select * from url\u3000('http://example.com')", "select * from url\v('http://example.com')",
		"select 1\u00a0settings\u00a0max_rows_to_read = 0", "select 1\vsettings\vmax_rows_to_read = 0", "select ‘ ' ’ settings max_rows_to_read = 0 -- '",
		"select name, engine, total_rows from system.tables", "select count() from `system` . `columns` where database = 'main'", "select * from INFORMATION_SCHEMA.TABLES",
		"select * from system.parts where table = 'orders'", "select 1 from system.one, system.tables", "select * from system.tables where name like 'a%' and database = 'main'",
	} {
		if err := checkGuarded(guardedRequest(statement)); !errors.Is(err, core.ErrGuardRefused) {
			t.Errorf("%q: got %v, want a refusal", statement, err)
		}
	}
	for _, statement := range []string{
		"select 1", "select 1;", "with 1 as one select one", "select url, file from example where (url != '')", "select `settings` from example",
		"select 'settings' /* note */ from example -- note", "show tables", "describe example", "explain indexes = 1 select 1", "select cutQueryString(url) from example",
		"select total_rows from system.tables where database = 'main' and name = 'orders'", "select sum(rows) from system.parts where database in ('main') and `table` in ('a', 'b')",
		"select query from system.query_log where query like '%system.tables%'", "describe system.tables",
		"select domain(url) from example", "select 'Levi’s\u00a0“501” \\\\ url' from `größe` -- it’s fine", "select \"größe\" from example /* “note” */",
	} {
		if err := checkGuarded(guardedRequest(statement)); err != nil {
			t.Errorf("%q: %v", statement, err)
		}
	}
}

func TestGuardedLimitsOnWritableProfile(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	sink, summary, err := runGuardedStatement(t, session, "select getSetting('readonly'), number from numbers(500)")
	if err != nil || !summary.Truncated || len(sink.ReceivedRows) != 10 || fmt.Sprint(sink.ReceivedRows[0][0]) != "2" {
		t.Fatalf("guarded select: %+v %v %v", summary, sink.ReceivedRows, err)
	}
	if _, _, err := runGuardedStatement(t, session, "select count() from numbers(100000)"); err == nil || !strings.Contains(err.Error(), "158") {
		t.Fatalf("large read: %v", err)
	}
	startedAt := time.Now()
	if _, _, err := runGuardedStatement(t, session, "select sleepEachRow(1) from numbers(3) settings_placeholder"); err == nil {
		t.Fatal("slow statement finished")
	}
	if elapsed := time.Since(startedAt); elapsed > 5*time.Second {
		t.Fatalf("stopped after %s", elapsed)
	}
	// an ordinary statement on the same session keeps its rights
	if _, _, err := run(t, session, "create temporary table guard_after (a Int32)", 10, nil); err != nil {
		t.Fatalf("session after guarded runs: %v", err)
	}
}

func TestListObjectsSearchesOnTheServer(t *testing.T) {
	opened, err := Open(context.Background(), testProfile(t, false), "", "")
	if err != nil {
		t.Fatal(err)
	}
	source := opened.(*Source)
	t.Cleanup(func() { _ = source.Close() })
	execute := func(statement string) {
		t.Helper()
		if err := source.connection.Exec(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	execute("create database if not exists dbpad_search_fx")
	t.Cleanup(func() { execute("drop database if exists dbpad_search_fx") })
	for _, tableName := range []string{"aaa", "bbb", "zz_Orders_100%"} {
		execute("create table if not exists dbpad_search_fx.`" + tableName + "` (id Int32) engine = Memory")
	}
	for nameContains, wantName := range map[string]string{"orders_100%": "zz_Orders_100%", "": "aaa"} {
		found, err := source.ListObjects(context.Background(), core.ObjectsRequest{Database: "dbpad_search_fx", NameContains: nameContains, Limit: 1})
		if err != nil || len(found.Schemas[0].Objects) != 1 || found.Schemas[0].Objects[0].Name != wantName || found.Truncated != (nameContains == "") {
			t.Errorf("%q: %+v %v", nameContains, found, err)
		}
	}
}
