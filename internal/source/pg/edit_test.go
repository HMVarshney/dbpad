package pg

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func mustExec(t *testing.T, session core.SQLSession, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, _, err := run(t, session, statement, 10, nil); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// describe runs query and describes its columns for editing.
func describe(t *testing.T, session core.SQLSession, query string) core.EditTarget {
	t.Helper()
	sink, _, err := run(t, session, query, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	target, err := session.(core.EditableSession).DescribeEditable(context.Background(), sink.ReceivedColumns)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func selectValue(t *testing.T, session core.SQLSession, query string) any {
	t.Helper()
	sink, _, err := run(t, session, query, 10, nil)
	if err != nil || len(sink.ReceivedRows) != 1 {
		t.Fatalf("%s: %v rows=%v", query, err, sink.ReceivedRows)
	}
	return sink.ReceivedRows[0][0]
}

func TestColumnProvenanceSurvivesCursor(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	mustExec(t, session, "drop table if exists dbpad_prov", "create table dbpad_prov (id int primary key, label text)", "insert into dbpad_prov values (1, 'a')")
	sink, _, err := run(t, session, "select id, label, 1+1 as two from dbpad_prov", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	columns := sink.ReceivedColumns
	if columns[0].SourceTableOID == 0 || columns[0].SourceTableOID != columns[1].SourceTableOID {
		t.Fatalf("table OIDs: %+v", columns)
	}
	if columns[0].SourceColumnNumber != 1 || columns[1].SourceColumnNumber != 2 {
		t.Errorf("column numbers: %+v", columns)
	}
	if columns[2].SourceTableOID != 0 || columns[2].SourceColumnNumber != 0 {
		t.Errorf("computed column has provenance: %+v", columns[2])
	}
	// Direct (non-cursor) path too.
	sink, _, err = run(t, session, "with x as (select 1) select id from dbpad_prov", 10, nil)
	if err != nil || sink.ReceivedColumns[0].SourceTableOID == 0 {
		t.Errorf("with-query provenance: %+v %v", sink.ReceivedColumns, err)
	}
}

func TestDescribeEditable(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	mustExec(t, session,
		"drop table if exists dbpad_ed_a, dbpad_ed_b, dbpad_ed_nopk, dbpad_ed_comp",
		"create table dbpad_ed_a (id int primary key, label text)",
		"create table dbpad_ed_b (id int primary key, a_id int)",
		"create table dbpad_ed_nopk (id int, label text)",
		"create table dbpad_ed_comp (org int, slot int, label text, primary key (org, slot))")

	target := describe(t, session, "select id, label from dbpad_ed_a")
	if !target.Editable || target.Table != "dbpad_ed_a" || target.Schema != "public" ||
		!reflect.DeepEqual(target.KeyColumns, []string{"id"}) || target.ColumnNames[1] != "label" {
		t.Errorf("plain table: %+v", target)
	}
	if target = describe(t, session, "select id, label from dbpad_ed_nopk"); target.Editable || target.Reason != "no primary key" {
		t.Errorf("no pk: %+v", target)
	}
	if target = describe(t, session, "select a.id, b.id from dbpad_ed_a a join dbpad_ed_b b on b.a_id = a.id"); target.Editable || !strings.Contains(target.Reason, "several tables") {
		t.Errorf("join: %+v", target)
	}
	if target = describe(t, session, "select label from dbpad_ed_a"); target.Editable || !strings.Contains(target.Reason, "primary key column id") {
		t.Errorf("missing pk column: %+v", target)
	}
	if target = describe(t, session, "select 1"); target.Editable {
		t.Errorf("no table: %+v", target)
	}
	if target = describe(t, session, "select org, slot, label from dbpad_ed_comp"); !target.Editable || !reflect.DeepEqual(target.KeyColumns, []string{"org", "slot"}) {
		t.Errorf("composite: %+v", target)
	}
	mustExec(t, session, "create or replace view dbpad_ed_view as select id, label from dbpad_ed_a")
	if target = describe(t, session, "select id, label from dbpad_ed_view"); target.Editable {
		t.Errorf("view: %+v", target)
	}
	mustExec(t, session, "drop view dbpad_ed_view")
}

func applyEdits(session core.SQLSession, target core.EditTarget, changes ...core.RowChange) (core.EditResult, error) {
	return session.(core.EditableSession).ApplyEdits(context.Background(), target, changes)
}

func setupEditTable(t *testing.T, session core.SQLSession) core.EditTarget {
	mustExec(t, session, "drop table if exists dbpad_ed_t", "create table dbpad_ed_t (id int primary key, label text, doc jsonb, amount numeric, at timestamptz, tags text[])",
		"insert into dbpad_ed_t (id, label) values (1, 'one'), (2, 'two'), (3, 'three')")
	return describe(t, session, "select id, label, doc, amount, at, tags from dbpad_ed_t")
}

func TestApplyBatchCommits(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	target := setupEditTable(t, session)
	result, err := applyEdits(session, target,
		core.RowChange{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{"label": "uno"}},
		core.RowChange{Kind: "insert", Values: map[string]any{"id": 4, "label": "four"}},
		core.RowChange{Kind: "delete", Key: map[string]any{"id": "3"}})
	if err != nil || result.Applied != 3 || result.InUserTransaction {
		t.Fatalf("%+v %v", result, err)
	}
	if got := selectValue(t, session, "select string_agg(id || ':' || label, ',' order by id) from dbpad_ed_t"); got != "1:uno,2:two,4:four" {
		t.Errorf("table: %v", got)
	}
}

func TestApplyRollsBackWholeBatch(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	target := setupEditTable(t, session)
	_, err := applyEdits(session, target,
		core.RowChange{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{"label": "changed"}},
		core.RowChange{Kind: "update", Key: map[string]any{"id": 99}, Values: map[string]any{"label": "ghost"}})
	if !errors.Is(err, core.ErrEditFailed) || !strings.Contains(err.Error(), "change 2 (update)") {
		t.Fatalf("got %v", err)
	}
	if got := selectValue(t, session, "select label from dbpad_ed_t where id = 1"); got != "one" {
		t.Errorf("first change persisted: %v", got)
	}
	_, err = applyEdits(session, target,
		core.RowChange{Kind: "delete", Key: map[string]any{"id": 2}},
		core.RowChange{Kind: "insert", Values: map[string]any{"id": 1, "label": "dup"}})
	if !errors.Is(err, core.ErrEditFailed) {
		t.Fatalf("duplicate insert: %v", err)
	}
	if got := selectValue(t, session, "select count(*) from dbpad_ed_t"); got != int64(3) {
		t.Errorf("rows after rollback: %v", got)
	}
	if session.(*Session).connection.PgConn().TxStatus() != 'I' {
		t.Error("session not idle after rollback")
	}
}

func TestApplyTypesRoundTrip(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	target := setupEditTable(t, session)
	_, err := applyEdits(session, target,
		core.RowChange{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{
			"doc": map[string]any{"a": []any{1, 2}}, "amount": "12345.678901234567890", "at": "2025-01-02T03:04:05Z", "tags": "{a,\"b c\"}"}},
		core.RowChange{Kind: "update", Key: map[string]any{"id": 2}, Values: map[string]any{"amount": 7.5, "label": nil}})
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]any{
		"select doc::text from dbpad_ed_t where id = 1":                   `{"a": [1, 2]}`,
		"select amount::text from dbpad_ed_t where id = 1":                "12345.678901234567890",
		"select (at at time zone 'utc')::text from dbpad_ed_t where id=1": "2025-01-02 03:04:05",
		"select tags[2] from dbpad_ed_t where id = 1":                     "b c",
		"select amount::text from dbpad_ed_t where id = 2":                "7.5",
		"select (label is null)::text from dbpad_ed_t where id = 2":       "true",
	}
	for query, want := range checks {
		if got := selectValue(t, session, query); got != want {
			t.Errorf("%s: got %v want %v", query, got, want)
		}
	}
	// JSON null into jsonb column means SQL NULL.
	if _, err := applyEdits(session, target, core.RowChange{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{"doc": nil}}); err != nil {
		t.Fatal(err)
	}
}

func TestCompositeKey(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	mustExec(t, session, "drop table if exists dbpad_ed_comp2", "create table dbpad_ed_comp2 (org int, slot int, label text, primary key (org, slot))",
		"insert into dbpad_ed_comp2 values (1,1,'a'),(1,2,'b')")
	target := describe(t, session, "select * from dbpad_ed_comp2")
	if _, err := applyEdits(session, target, core.RowChange{Kind: "update", Key: map[string]any{"org": 1}, Values: map[string]any{"label": "x"}}); !errors.Is(err, core.ErrEditInvalid) {
		t.Errorf("partial key: %v", err)
	}
	if _, err := applyEdits(session, target, core.RowChange{Kind: "update", Key: map[string]any{"org": 1, "slot": 2}, Values: map[string]any{"label": "x"}}); err != nil {
		t.Fatal(err)
	}
	if got := selectValue(t, session, "select string_agg(label, ',' order by slot) from dbpad_ed_comp2"); got != "a,x" {
		t.Errorf("got %v", got)
	}
}

func TestEditsInsideUserTransaction(t *testing.T) {
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	managerRun := func(statement string) *coretest.CollectingSink {
		t.Helper()
		sink, _, err := coretest.ManagerRun(t, manager, "tab-edit", profile.ID, statement, 10, nil)
		if err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
		return sink
	}
	managerRun("drop table if exists dbpad_ed_tx")
	managerRun("create table dbpad_ed_tx (id int primary key, label text)")
	managerRun("insert into dbpad_ed_tx values (1, 'one')")
	columns := managerRun("select id, label from dbpad_ed_tx").ReceivedColumns
	managerRun("begin")

	withEditable := func(use func(core.EditableSession, core.EditTarget)) {
		t.Helper()
		err := manager.WithSession(context.Background(), "tab-edit", profile.ID, "", func(session core.SQLSession) error {
			editable := session.(core.EditableSession)
			target, err := editable.DescribeEditable(context.Background(), columns)
			if err != nil || !target.Editable {
				t.Fatalf("describe in tx: %+v %v", target, err)
			}
			use(editable, target)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	withEditable(func(editable core.EditableSession, target core.EditTarget) {
		result, err := editable.ApplyEdits(context.Background(), target, []core.RowChange{{Kind: "insert", Values: map[string]any{"id": 2, "label": "two"}}})
		if err != nil || !result.InUserTransaction || result.Applied != 1 {
			t.Fatalf("%+v %v", result, err)
		}
		// A failing batch must roll back to the savepoint only and keep the tx usable.
		_, err = editable.ApplyEdits(context.Background(), target, []core.RowChange{
			{Kind: "insert", Values: map[string]any{"id": 3, "label": "three"}},
			{Kind: "insert", Values: map[string]any{"id": 1, "label": "dup"}}})
		if !errors.Is(err, core.ErrEditFailed) {
			t.Fatalf("expected failure, got %v", err)
		}
	})
	if got := managerRun("select count(*) from dbpad_ed_tx").ReceivedRows[0][0]; got != int64(2) {
		t.Errorf("inside tx: %v rows, want 2 (id 2 kept, id 3 rolled back)", got)
	}
	managerRun("select 1")
	managerRun("rollback")
	if got := managerRun("select count(*) from dbpad_ed_tx").ReceivedRows[0][0]; got != int64(1) {
		t.Errorf("after user rollback: %v rows, want 1", got)
	}

	// A failed (aborted) transaction refuses edits.
	managerRun("begin")
	if _, _, err := coretest.ManagerRun(t, manager, "tab-edit", profile.ID, "select 1/0", 10, nil); err == nil {
		t.Fatal("expected division error")
	}
	withEditableFailed := manager.WithSession(context.Background(), "tab-edit", profile.ID, "", func(session core.SQLSession) error {
		_, err := session.(core.EditableSession).ApplyEdits(context.Background(),
			core.EditTarget{Editable: true, TableOID: columns[0].SourceTableOID, ColumnNames: map[int]string{1: "label"}},
			[]core.RowChange{{Kind: "insert", Values: map[string]any{"label": "x"}}})
		return err
	})
	if !errors.Is(withEditableFailed, core.ErrEditFailed) {
		t.Errorf("failed tx: %v", withEditableFailed)
	}
	managerRun("rollback")
}

func TestReadOnlyProfileRefusesEdits(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, true))
	editable := session.(core.EditableSession)
	if _, err := editable.ApplyEdits(context.Background(), core.EditTarget{Editable: true, TableOID: 1}, []core.RowChange{{Kind: "delete", Key: map[string]any{"id": 1}}}); !errors.Is(err, core.ErrReadOnlyProfile) {
		t.Errorf("apply: %v", err)
	}
	if _, err := editable.PreviewEdits(context.Background(), core.EditTarget{Editable: true, TableOID: 1}, nil); !errors.Is(err, core.ErrReadOnlyProfile) {
		t.Errorf("preview: %v", err)
	}
}

func TestEditInjectionIsHarmless(t *testing.T) {
	session := coretest.MustOpenSession(t, Open, testProfile(t, false))
	target := setupEditTable(t, session)
	_, err := applyEdits(session, target, core.RowChange{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{`label" = 'x', "id`: "boom"}})
	if !errors.Is(err, core.ErrEditInvalid) {
		t.Errorf("foreign column: %v", err)
	}
	if _, err = applyEdits(session, target, core.RowChange{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{"label": "'); drop table dbpad_ed_t; --"}}); err != nil {
		t.Fatal(err)
	}
	if got := selectValue(t, session, "select label from dbpad_ed_t where id = 1"); got != "'); drop table dbpad_ed_t; --" {
		t.Errorf("stored %v", got)
	}
	// A tampered target cannot smuggle in a column that is not in the table.
	forged := target
	forged.ColumnNames = map[int]string{0: `id"; drop table dbpad_ed_t; --`}
	if _, err = applyEdits(session, forged, core.RowChange{Kind: "delete", Key: map[string]any{"id": 1}}); !errors.Is(err, core.ErrEditInvalid) {
		t.Errorf("forged target: %v", err)
	}
	previews, err := session.(core.EditableSession).PreviewEdits(context.Background(), target,
		[]core.RowChange{{Kind: "update", Key: map[string]any{"id": 1}, Values: map[string]any{"label": "it's"}}})
	if err != nil || previews[0] != `UPDATE "public"."dbpad_ed_t" SET "label" = 'it''s' WHERE "id" = 1` {
		t.Errorf("preview %v %v", previews, err)
	}
	for _, invalid := range []core.RowChange{
		{Kind: "update", Key: map[string]any{"id": 1}},
		{Kind: "update", Values: map[string]any{"label": "x"}},
		{Kind: "truncate"},
		{Kind: "delete", Key: map[string]any{"id": 1, "label": "x"}},
	} {
		if _, err := applyEdits(session, target, invalid); !errors.Is(err, core.ErrEditInvalid) {
			t.Errorf("%+v: %v", invalid, err)
		}
	}
}
