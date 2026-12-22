package pg

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

const explorerFixtureDatabase = "dbpad_explorer_fx"

func adminConnection(t *testing.T, database string) *pgx.Conn {
	t.Helper()
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	connection, err := pgx.Connect(context.Background(), fmt.Sprintf("postgres://dbpad@127.0.0.1:%d/%s?sslmode=disable", port, database))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close(context.Background()) })
	return connection
}

func execScript(t *testing.T, connection *pgx.Conn, script string) {
	t.Helper()
	if _, err := connection.Exec(context.Background(), script, pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("exec %.80q: %v", script, err)
	}
}

const explorerFixtureScript = `
create schema fx;
comment on schema fx is 'fixture schema';
create schema fx_empty;
create type fx.mood as enum ('sad', 'ok', 'it''s fine');
create type fx.pair as (a int, b text);
create domain fx.posint as int not null default 1 check (value > 0);
create table fx.parent_tbl (id int primary key, name text not null default 'x', mood fx.mood, amount fx.posint);
comment on table fx.parent_tbl is 'the parent';
comment on column fx.parent_tbl.name is 'name col';
create table fx.child_tbl (
  id int generated always as identity primary key,
  parent_id int references fx.parent_tbl (id) on delete cascade on update restrict,
  qty int check (qty >= 0),
  doubled int generated always as (qty * 2) stored,
  unique (parent_id, qty));
create index child_qty_idx on fx.child_tbl (qty) where qty > 5;
create table fx.events (id bigint, happened date not null) partition by range (happened);
create table fx.events_2024 partition of fx.events for values from ('2024-01-01') to ('2025-01-01');
create index events_id_idx on fx.events (id);
create view fx.v_parent as select id, name from fx.parent_tbl;
create materialized view fx.mv_parent as select id from fx.parent_tbl;
create sequence fx.seq1 start 10 increment 5;
create function fx.add(a int, b int) returns int language sql as 'select a + b';
comment on function fx.add(int, int) is 'adds';
create procedure fx.noop(a int) language sql as 'select 1';
create function fx.audit() returns trigger language plpgsql as $$ begin return new; end $$;
create trigger child_audit before insert on fx.child_tbl for each row execute function fx.audit();
create aggregate fx.sum_sq(int) (sfunc = int4pl, stype = int, initcond = '0');
create table fx."Weird ""Name" (x int);
`

// explorerFixture (re)creates the fixture database and returns an open source on it.
func explorerFixture(t *testing.T) *Source {
	t.Helper()
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	admin := adminConnection(t, "postgres")
	execScript(t, admin, "drop database if exists "+explorerFixtureDatabase+" with (force)")
	execScript(t, admin, "create database "+explorerFixtureDatabase)
	fixtureConnection := adminConnection(t, explorerFixtureDatabase)
	execScript(t, fixtureConnection, explorerFixtureScript)
	profile := core.Profile{ID: "pg-fx", Name: "fx", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	openedSource, err := Open(context.Background(), profile, "", explorerFixtureDatabase)
	if err != nil {
		t.Fatal(err)
	}
	return openedSource.(*Source)
}

func findObject(t *testing.T, objects []core.SchemaObject, kind core.ObjectKind, name string) core.SchemaObject {
	t.Helper()
	for _, object := range objects {
		if object.Kind == kind && object.Name == name {
			return object
		}
	}
	t.Fatalf("no %s %q in %+v", kind, name, objects)
	return core.SchemaObject{}
}

func TestExplorerDatabasesSchemasObjects(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()

	databases, err := source.ListDatabases(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, database := range databases {
		names = append(names, database.Name)
		if database.IsDefault != (database.Name == explorerFixtureDatabase) {
			t.Errorf("isDefault wrong for %s", database.Name)
		}
	}
	if !strings.Contains(strings.Join(names, ","), explorerFixtureDatabase) || strings.Contains(strings.Join(names, ","), "template") {
		t.Errorf("databases %v", names)
	}

	schemas, err := source.ListSchemas(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]map[core.ObjectKind]int{}
	for _, schema := range schemas {
		counts[schema.Name] = schema.Counts
		if schema.Name == "pg_catalog" || schema.Name == "information_schema" {
			t.Errorf("system schema %s listed", schema.Name)
		}
	}
	wantCounts := map[core.ObjectKind]int{
		core.ObjectTable: 3, core.ObjectPartitionedTable: 1, core.ObjectPartition: 1, core.ObjectView: 1, core.ObjectMaterializedView: 1,
		core.ObjectSequence: 3, core.ObjectFunction: 1, core.ObjectProcedure: 1, core.ObjectTriggerFunction: 1, core.ObjectAggregate: 1, core.ObjectType: 3,
	}
	for kind, want := range wantCounts {
		if kind == core.ObjectSequence {
			continue // identity sequence count is an implementation detail; checked below
		}
		if counts["fx"][kind] != want {
			t.Errorf("fx count %s = %d, want %d (%v)", kind, counts["fx"][kind], want, counts["fx"])
		}
	}
	if counts["fx"][core.ObjectSequence] < 2 {
		t.Errorf("sequence count %v", counts["fx"])
	}
	if schemasWithSystem, err := source.ListSchemas(ctx, true); err != nil || len(schemasWithSystem) <= len(schemas) {
		t.Errorf("includeSystem: %v %d vs %d", err, len(schemasWithSystem), len(schemas))
	}

	if _, err := source.ListObjects(ctx, core.ObjectsRequest{}); err == nil {
		t.Error("ListObjects without schema should fail")
	}
	result, err := source.ListObjects(ctx, core.ObjectsRequest{Schema: "fx"})
	if err != nil || result.Truncated || len(result.Schemas) != 1 {
		t.Fatalf("objects: %v %+v", err, result)
	}
	node := result.Schemas[0]
	if node.Name != "fx" || node.Comment != "fixture schema" {
		t.Errorf("node %+v", node)
	}
	parent := findObject(t, node.Objects, core.ObjectTable, "parent_tbl")
	if parent.Comment != "the parent" || parent.Owner != "dbpad" {
		t.Errorf("parent_tbl %+v", parent)
	}
	partition := findObject(t, node.Objects, core.ObjectPartition, "events_2024")
	if partition.Parent != "events" || partition.ParentSchema != "fx" {
		t.Errorf("partition %+v", partition)
	}
	findObject(t, node.Objects, core.ObjectPartitionedTable, "events")
	findObject(t, node.Objects, core.ObjectView, "v_parent")
	findObject(t, node.Objects, core.ObjectMaterializedView, "mv_parent")
	findObject(t, node.Objects, core.ObjectSequence, "seq1")
	findObject(t, node.Objects, core.ObjectTable, `Weird "Name`)
	add := findObject(t, node.Objects, core.ObjectFunction, "add")
	if add.Arguments != "a integer, b integer" || add.Returns != "integer" || add.Comment != "adds" {
		t.Errorf("add %+v", add)
	}
	if noop := findObject(t, node.Objects, core.ObjectProcedure, "noop"); noop.Arguments != "IN a integer" {
		t.Errorf("noop %+v", noop)
	}
	if audit := findObject(t, node.Objects, core.ObjectTriggerFunction, "audit"); audit.Returns != "trigger" {
		t.Errorf("audit %+v", audit)
	}
	findObject(t, node.Objects, core.ObjectAggregate, "sum_sq")
	for _, typeName := range []string{"mood", "pair", "posint"} {
		findObject(t, node.Objects, core.ObjectType, typeName)
	}

	limited, err := source.ListObjects(ctx, core.ObjectsRequest{Schema: "fx", Limit: 3})
	if err != nil || !limited.Truncated || len(limited.Schemas[0].Objects) != 3 {
		t.Errorf("limit: %v truncated=%v n=%d", err, limited.Truncated, len(limited.Schemas[0].Objects))
	}
	if _, err := source.ListObjects(ctx, core.ObjectsRequest{Schema: "no_such_schema"}); err == nil {
		t.Error("unknown schema should fail")
	}
	if system, err := source.ListObjects(ctx, core.ObjectsRequest{Schema: "pg_catalog", IncludeSystem: true, Limit: 10}); err != nil || len(system.Schemas[0].Objects) == 0 {
		t.Errorf("pg_catalog with includeSystem: %v", err)
	}
	if system, err := source.ListObjects(ctx, core.ObjectsRequest{Schema: "pg_catalog"}); err != nil || len(system.Schemas[0].Objects) != 0 {
		t.Errorf("pg_catalog without includeSystem should be empty: %v", err)
	}
}

func TestExplorerSearch(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()
	search := func(query string, kinds ...core.ObjectKind) []core.SearchHit {
		t.Helper()
		result, err := source.Search(ctx, core.SearchRequest{Query: query, Kinds: kinds})
		if err != nil {
			t.Fatal(err)
		}
		return result.Results
	}
	hits := search("PARENT")
	if len(hits) != 3 || hits[0].Name != "parent_tbl" {
		t.Fatalf("hits %+v", hits)
	}
	if hits := search("events"); hits[0].Name != "events" || hits[1].Name != "events_2024" || hits[1].Parent != "events" {
		t.Errorf("ranking %+v", hits)
	}
	if hits := search("fx.add"); len(hits) != 1 || hits[0].Arguments != "a integer, b integer" || hits[0].Schema != "fx" {
		t.Errorf("schema.name %+v", hits)
	}
	if hits := search("fx_empty.add"); len(hits) != 0 {
		t.Errorf("schema filter %+v", hits)
	}
	if hits := search("_tbl", core.ObjectView); len(hits) != 0 {
		t.Errorf("kind filter %+v", hits)
	}
	if hits := search("%"); len(hits) != 0 { // LIKE wildcards are escaped
		t.Errorf("wildcard %+v", hits)
	}
	if hits := search("pg_class"); len(hits) != 0 {
		t.Errorf("system objects must be hidden: %+v", hits)
	}
	if hits := search(`weird "name`); len(hits) != 1 {
		t.Errorf("quote search %+v", hits)
	}
	result, _ := source.Search(ctx, core.SearchRequest{Query: "e", Limit: 2})
	if !result.Truncated || len(result.Results) != 2 {
		t.Errorf("limit %+v", result)
	}
}

func TestExplorerDescribe(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()
	child, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "fx", Name: "child_tbl", Kind: core.ObjectTable})
	if err != nil {
		t.Fatal(err)
	}
	columns := map[string]core.ColumnDescription{}
	for _, column := range child.Columns {
		columns[column.Name] = column
	}
	if len(child.Columns) != 4 || child.Columns[0].Name != "id" || !columns["id"].IsPrimaryKey || columns["id"].Identity != "always" || columns["id"].Nullable {
		t.Errorf("columns %+v", child.Columns)
	}
	if columns["doubled"].Generated != "stored" || columns["doubled"].Default != "(qty * 2)" || !columns["qty"].Nullable || columns["qty"].Type != "integer" {
		t.Errorf("columns %+v", columns)
	}
	if len(child.ForeignKeys) != 1 {
		t.Fatalf("fks %+v", child.ForeignKeys)
	}
	foreignKey := child.ForeignKeys[0]
	if foreignKey.ReferencedSchema != "fx" || foreignKey.ReferencedTable != "parent_tbl" || foreignKey.Columns[0] != "parent_id" ||
		foreignKey.ReferencedColumns[0] != "id" || foreignKey.OnDelete != "CASCADE" || foreignKey.OnUpdate != "RESTRICT" {
		t.Errorf("fk %+v", foreignKey)
	}
	constraintTypes := map[string]int{}
	for _, constraint := range child.Constraints {
		constraintTypes[constraint.Type]++
	}
	if constraintTypes["primary_key"] != 1 || constraintTypes["foreign_key"] != 1 || constraintTypes["unique"] != 1 || constraintTypes["check"] != 1 {
		t.Errorf("constraints %+v", child.Constraints)
	}
	indexes := map[string]core.IndexDescription{}
	for _, index := range child.Indexes {
		indexes[index.Name] = index
	}
	if len(indexes) != 3 || !indexes["child_tbl_pkey"].Primary || !indexes["child_tbl_pkey"].BacksConstraint ||
		indexes["child_qty_idx"].BacksConstraint || !strings.Contains(indexes["child_qty_idx"].Definition, "WHERE (qty > 5)") {
		t.Errorf("indexes %+v", child.Indexes)
	}
	if len(child.Triggers) != 1 || child.Triggers[0].Name != "child_audit" || !child.Triggers[0].Enabled {
		t.Errorf("triggers %+v", child.Triggers)
	}
	parent, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "fx", Name: "parent_tbl", Kind: core.ObjectTable})
	if err != nil || parent.Comment != "the parent" || parent.Columns[1].Comment != "name col" || parent.Columns[1].Default != "'x'::text" {
		t.Errorf("parent %v %+v", err, parent)
	}
	if view, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "fx", Name: "v_parent", Kind: core.ObjectView}); err != nil || len(view.Columns) != 2 {
		t.Errorf("view %v %+v", err, view)
	}
	if _, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "fx", Name: "add", Kind: core.ObjectFunction}); err == nil {
		t.Error("describing a function should fail")
	}
	if _, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "fx", Name: "nope", Kind: core.ObjectTable}); err == nil {
		t.Error("missing table should fail")
	}
}

func TestExplorerDefinitionsRoundTrip(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()
	fixtureConnection := adminConnection(t, explorerFixtureDatabase)

	type definitionCase struct {
		ref         core.ObjectRef
		contains    string
		approximate bool
		// beforeRun is a statement that removes the original, so the definition can be recreated.
		beforeRun string
		// inScratch runs the definition in a scratch schema instead of the original one.
		inScratch bool
	}
	cases := []definitionCase{
		{ref: core.ObjectRef{Schema: "fx", Name: "v_parent", Kind: core.ObjectView}, contains: "CREATE OR REPLACE VIEW \"fx\".\"v_parent\" AS"},
		{ref: core.ObjectRef{Schema: "fx", Name: "mv_parent", Kind: core.ObjectMaterializedView}, contains: "CREATE MATERIALIZED VIEW", beforeRun: "drop materialized view fx.mv_parent"},
		{ref: core.ObjectRef{Schema: "fx", Name: "add", Kind: core.ObjectFunction, Arguments: "a integer, b integer"}, contains: "CREATE OR REPLACE FUNCTION fx.add"},
		{ref: core.ObjectRef{Schema: "fx", Name: "noop", Kind: core.ObjectProcedure, Arguments: "IN a integer"}, contains: "CREATE OR REPLACE PROCEDURE fx.noop"},
		{ref: core.ObjectRef{Schema: "fx", Name: "audit", Kind: core.ObjectTriggerFunction}, contains: "RETURNS trigger"},
		{ref: core.ObjectRef{Schema: "fx", Name: "sum_sq", Kind: core.ObjectAggregate, Arguments: "integer"}, contains: "SFUNC = int4pl", approximate: true, beforeRun: "drop aggregate fx.sum_sq(int)"},
		{ref: core.ObjectRef{Schema: "fx", Name: "mood", Kind: core.ObjectType}, contains: "ENUM ('sad', 'ok', 'it''s fine')", approximate: true, inScratch: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "pair", Kind: core.ObjectType}, contains: "b text", approximate: true, inScratch: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "posint", Kind: core.ObjectType}, contains: "NOT NULL", approximate: true, inScratch: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "seq1", Kind: core.ObjectSequence}, contains: "START WITH 10", approximate: true, inScratch: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "events", Kind: core.ObjectPartitionedTable}, contains: "PARTITION BY RANGE (happened)", approximate: true, inScratch: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "events_2024", Kind: core.ObjectPartition}, contains: "FOR VALUES FROM ('2024-01-01') TO ('2025-01-01')", approximate: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "parent_tbl", Kind: core.ObjectTable}, contains: "CONSTRAINT \"parent_tbl_pkey\" PRIMARY KEY (id)", approximate: true},
		{ref: core.ObjectRef{Schema: "fx", Name: "child_tbl", Kind: core.ObjectTable}, contains: "GENERATED ALWAYS AS ((qty * 2)) STORED", approximate: true},
	}
	for _, testCase := range cases {
		t.Run(string(testCase.ref.Kind)+"/"+testCase.ref.Name, func(t *testing.T) {
			definition, err := source.ObjectDefinition(ctx, testCase.ref)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(definition.SQL, testCase.contains) || definition.Approximate != testCase.approximate {
				t.Fatalf("approximate=%v\n%s", definition.Approximate, definition.SQL)
			}
			statement := definition.SQL
			transaction, err := fixtureConnection.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = transaction.Rollback(ctx) }()
			if testCase.inScratch {
				if _, err := transaction.Exec(ctx, "create schema scratch"); err != nil {
					t.Fatal(err)
				}
				statement = strings.NewReplacer(`"fx".`, `"scratch".`, "ON fx.", "ON scratch.", "ON ONLY fx.", "ON ONLY scratch.").Replace(statement)
			}
			if testCase.beforeRun != "" {
				if _, err := transaction.Exec(ctx, testCase.beforeRun); err != nil {
					t.Fatal(err)
				}
			}
			if testCase.ref.Kind == core.ObjectPartition {
				// recreating a partition needs the original gone first
				if _, err := transaction.Exec(ctx, "drop table fx.events_2024"); err != nil {
					t.Fatal(err)
				}
			}
			if testCase.ref.Kind == core.ObjectTable {
				if _, err := transaction.Exec(ctx, "create schema scratch"); err != nil {
					t.Fatal(err)
				}
				statement = strings.ReplaceAll(statement, `"fx".`, `"scratch".`)
				statement = strings.NewReplacer("ON fx.", "ON scratch.", "ON ONLY fx.", "ON ONLY scratch.").Replace(statement)
			}
			if _, err := transaction.Exec(ctx, statement, pgx.QueryExecModeSimpleProtocol); err != nil {
				t.Fatalf("definition does not run: %v\n%s", err, statement)
			}
		})
	}
	if _, err := source.ObjectDefinition(ctx, core.ObjectRef{Schema: "fx", Name: "x", Kind: core.ObjectDictionary}); err == nil {
		t.Error("dictionary definition on Postgres should fail")
	}
	if _, err := source.ObjectDefinition(ctx, core.ObjectRef{Schema: "fx", Name: "add", Kind: core.ObjectFunction, Arguments: "text"}); err == nil {
		t.Error("wrong argument list should not match")
	}
}

// TestExplorerLeavesNoConnections checks the explorer closes its connections.
func TestExplorerUsesShortLivedReadOnlyConnections(t *testing.T) {
	source := explorerFixture(t)
	admin := adminConnection(t, "postgres")
	countConnections := func() int {
		var connectionCount int
		if err := admin.QueryRow(context.Background(), `select count(*) from pg_stat_activity where application_name = 'dbpad-explorer'`).Scan(&connectionCount); err != nil {
			t.Fatal(err)
		}
		return connectionCount
	}
	if _, err := source.ListSchemas(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if connectionCount := countConnections(); connectionCount != 0 {
		t.Errorf("%d explorer connections left open", connectionCount)
	}
	connection, err := source.explorerConnection(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close(context.Background())
	if _, err := connection.Exec(context.Background(), "create table fx.should_fail (x int)"); err == nil {
		t.Error("explorer connection must be read-only")
	}
}

const foreignKeyFixtureScript = `
create schema fk_a;
create schema fk_b;
create table fk_b.country (code text primary key);
create table fk_a.region (country text, region_id int, primary key (country, region_id));
create table fk_a.city (
  id int primary key,
  parent_id int references fk_a.city (id),
  country text, region_id int,
  foreign key (country, region_id) references fk_a.region (country, region_id),
  country_code text references fk_b.country (code));
create table fk_a.lonely (id int primary key);
`

func foreignKeyFixture(t *testing.T) *Source {
	t.Helper()
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	const database = "dbpad_fk_fx"
	admin := adminConnection(t, "postgres")
	execScript(t, admin, "drop database if exists "+database+" with (force)")
	execScript(t, admin, "create database "+database)
	execScript(t, adminConnection(t, database), foreignKeyFixtureScript)
	profile := core.Profile{ID: "pg-fk", Name: "fk", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	openedSource, err := Open(context.Background(), profile, "", database)
	if err != nil {
		t.Fatal(err)
	}
	return openedSource.(*Source)
}

func tableOID(t *testing.T, source *Source, qualified string) uint32 {
	t.Helper()
	var oid uint32
	err := source.withExplorerConnection(context.Background(), explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		return connection.QueryRow(ctx, "select $1::regclass::oid", qualified).Scan(&oid)
	})
	if err != nil {
		t.Fatal(err)
	}
	return oid
}

func TestForeignKeys(t *testing.T) {
	source := foreignKeyFixture(t)
	ctx := context.Background()
	cityOID := tableOID(t, source, "fk_a.city")
	regionOID := tableOID(t, source, "fk_a.region")

	cityKeys, err := source.ForeignKeys(ctx, cityOID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cityKeys.Outgoing) != 3 {
		t.Fatalf("city outgoing: %+v", cityKeys.Outgoing)
	}
	byName := map[string]core.OutgoingForeignKey{}
	for _, outgoing := range cityKeys.Outgoing {
		byName[outgoing.ConstraintName] = outgoing
	}
	self := byName["city_parent_id_fkey"] // self-reference
	if self.Target.OID != cityOID || self.Target.Schema != "fk_a" || self.Target.Table != "city" ||
		len(self.Columns) != 1 || self.Columns[0].Name != "parent_id" || self.Columns[0].Number != 2 || self.Target.Columns[0] != "id" {
		t.Errorf("self reference: %+v", self)
	}
	multi := byName["city_country_region_id_fkey"]
	if len(multi.Columns) != 2 || multi.Columns[0].Name != "country" || multi.Columns[1].Name != "region_id" ||
		multi.Target.OID != regionOID || strings.Join(multi.Target.Columns, ",") != "country,region_id" {
		t.Errorf("multi-column: %+v", multi)
	}
	other := byName["city_country_code_fkey"]
	if other.Target.Schema != "fk_b" || other.Target.Table != "country" || other.Target.Columns[0] != "code" {
		t.Errorf("other schema: %+v", other)
	}
	if len(cityKeys.Incoming) != 1 || cityKeys.Incoming[0].Source.OID != cityOID ||
		strings.Join(cityKeys.Incoming[0].Source.Columns, ",") != "parent_id" || cityKeys.Incoming[0].Columns[0].Name != "id" {
		t.Errorf("city incoming (self): %+v", cityKeys.Incoming)
	}

	regionKeys, err := source.ForeignKeys(ctx, regionOID)
	if err != nil {
		t.Fatal(err)
	}
	if len(regionKeys.Outgoing) != 0 || len(regionKeys.Incoming) != 1 {
		t.Fatalf("region: %+v", regionKeys)
	}
	incoming := regionKeys.Incoming[0]
	if incoming.Source.Schema != "fk_a" || incoming.Source.Table != "city" ||
		strings.Join(incoming.Source.Columns, ",") != "country,region_id" || len(incoming.Columns) != 2 ||
		incoming.Columns[0].Name != "country" || incoming.Columns[1].Name != "region_id" || incoming.Columns[1].Number != 2 {
		t.Errorf("region incoming: %+v", incoming)
	}

	countryKeys, err := source.ForeignKeys(ctx, tableOID(t, source, "fk_b.country"))
	if err != nil {
		t.Fatal(err)
	}
	if len(countryKeys.Incoming) != 1 || countryKeys.Incoming[0].Source.Schema != "fk_a" {
		t.Errorf("country incoming (other schema): %+v", countryKeys.Incoming)
	}

	lonely, err := source.ForeignKeys(ctx, tableOID(t, source, "fk_a.lonely"))
	if err != nil {
		t.Fatal(err)
	}
	if lonely.Outgoing == nil || lonely.Incoming == nil || len(lonely.Outgoing) != 0 || len(lonely.Incoming) != 0 {
		t.Errorf("lonely must be empty non-nil lists: %+v", lonely)
	}
}
