package ch

import (
	"context"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

var explorerFixtureStatements = []string{
	"DROP DATABASE IF EXISTS dbpad_explorer_fx SYNC",
	"DROP DATABASE IF EXISTS dbpad_explorer_other SYNC",
	"DROP FUNCTION IF EXISTS dbpad_fx_double",
	"CREATE DATABASE dbpad_explorer_fx COMMENT 'fixture db'",
	"CREATE DATABASE dbpad_explorer_other",
	`CREATE TABLE dbpad_explorer_fx.events (id UInt64 COMMENT 'identifier', day Date, label Nullable(String) DEFAULT NULL, doubled UInt64 MATERIALIZED id * 2,
		INDEX label_idx label TYPE bloom_filter GRANULARITY 4)
		ENGINE = MergeTree PARTITION BY toYYYYMM(day) ORDER BY (id, day) TTL day + INTERVAL 1 YEAR SETTINGS index_granularity = 8192 COMMENT 'event table'`,
	"INSERT INTO dbpad_explorer_fx.events SELECT 1, toDate('2030-01-01'), 'a' UNION ALL SELECT 2, toDate('2030-02-01'), NULL",
	"CREATE VIEW dbpad_explorer_fx.events_view AS SELECT id, label FROM dbpad_explorer_fx.events",
	"CREATE TABLE dbpad_explorer_fx.events_target (id UInt64) ENGINE = MergeTree ORDER BY id",
	"CREATE MATERIALIZED VIEW dbpad_explorer_fx.events_mv TO dbpad_explorer_fx.events_target AS SELECT id FROM dbpad_explorer_fx.events",
	`CREATE DICTIONARY dbpad_explorer_fx.events_dict (id UInt64, label String) PRIMARY KEY id
		SOURCE(CLICKHOUSE(TABLE 'events_target' DB 'dbpad_explorer_fx')) LAYOUT(FLAT()) LIFETIME(0)`,
	"CREATE TABLE dbpad_explorer_other.other_events (id UInt64) ENGINE = Memory",
	"CREATE FUNCTION dbpad_fx_double AS (value) -> value * 2",
}

func explorerFixture(t *testing.T) *Source {
	t.Helper()
	profile := testProfile(t, false)
	openedSource, err := Open(context.Background(), profile, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = openedSource.Close() })
	session, err := openedSource.(core.SQLSource).OpenSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, statement := range explorerFixtureStatements {
		sink := &coretest.CollectingSink{}
		if _, err := session.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), SQL: statement, RowCap: 10}, sink); err != nil {
			t.Fatalf("%.60s: %v", statement, err)
		}
	}
	return openedSource.(*Source)
}

func TestExplorerCatalog(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()

	databases, err := source.ListDatabases(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]core.DatabaseInfo{}
	for _, database := range databases {
		names[database.Name] = database
	}
	if _, found := names["dbpad_explorer_fx"]; !found || names["system"].Name != "" || !names["default"].IsDefault {
		t.Errorf("databases %+v", databases)
	}
	if withSystem, err := source.ListDatabases(ctx, true); err != nil || len(withSystem) <= len(databases) {
		t.Errorf("includeSystem %v", err)
	}

	if _, err := source.ListObjects(ctx, core.ObjectsRequest{}); err == nil {
		t.Error("ListObjects without database should fail")
	}
	result, err := source.ListObjects(ctx, core.ObjectsRequest{Database: "dbpad_explorer_fx"})
	if err != nil || result.Truncated {
		t.Fatalf("objects: %v %+v", err, result)
	}
	if len(result.Schemas) != 2 || result.Schemas[0].Name != "dbpad_explorer_fx" || result.Schemas[0].Comment != "fixture db" {
		t.Fatalf("schemas %+v", result.Schemas)
	}
	kinds := map[string]core.SchemaObject{}
	for _, object := range result.Schemas[0].Objects {
		kinds[object.Name] = object
	}
	if kinds["events"].Kind != core.ObjectTable || kinds["events"].Engine != "MergeTree" || kinds["events"].Comment != "event table" ||
		kinds["events"].EstimatedRows != nil || kinds["events"].TotalBytes != nil {
		t.Errorf("events %+v", kinds["events"])
	}
	if kinds["events_view"].Kind != core.ObjectView || kinds["events_mv"].Kind != core.ObjectMaterializedView || kinds["events_dict"].Kind != core.ObjectDictionary {
		t.Errorf("kinds %+v", kinds)
	}
	for objectName := range kinds {
		if strings.HasPrefix(objectName, ".inner") {
			t.Errorf("inner table %s listed", objectName)
		}
	}
	functionNode := result.Schemas[1]
	if !functionNode.Global || functionNode.Name != "" {
		t.Fatalf("function node %+v", functionNode)
	}
	foundFunction := false
	for _, object := range functionNode.Objects {
		foundFunction = foundFunction || (object.Kind == core.ObjectFunction && object.Name == "dbpad_fx_double")
	}
	if !foundFunction {
		t.Errorf("UDF missing: %+v", functionNode.Objects)
	}
	limited, err := source.ListObjects(ctx, core.ObjectsRequest{Database: "dbpad_explorer_fx", Limit: 2})
	if err != nil || !limited.Truncated || len(limited.Schemas[0].Objects) != 2 {
		t.Errorf("limit: %v %+v", err, limited)
	}
	if _, err := source.ListObjects(ctx, core.ObjectsRequest{Database: "no_such_db"}); err == nil {
		t.Error("unknown database should fail")
	}
}

func TestExplorerDirectSearchNeedsDatabase(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()
	if _, err := source.Search(ctx, core.SearchRequest{Query: "events"}); err == nil {
		t.Error("an unscoped system.tables search must be refused")
	}
	result, err := source.Search(ctx, core.SearchRequest{Query: "EVENTS", Database: "dbpad_explorer_fx"})
	if err != nil || len(result.Results) != 5 || result.Results[0].Name != "events" {
		t.Errorf("scoped search: %v %+v", err, result)
	}
	if hits, _ := source.Search(ctx, core.SearchRequest{Query: "events", Database: "dbpad_explorer_fx", Kinds: []core.ObjectKind{core.ObjectDictionary}}); len(hits.Results) != 1 || hits.Results[0].Kind != core.ObjectDictionary {
		t.Errorf("kind dictionary %+v", hits)
	}
	if hits, _ := source.Search(ctx, core.SearchRequest{Query: "'; drop table x; --", Database: "dbpad_explorer_fx"}); len(hits.Results) != 0 {
		t.Errorf("injection %+v", hits)
	}
	if limited, _ := source.Search(ctx, core.SearchRequest{Query: "e", Database: "dbpad_explorer_fx", Limit: 2}); !limited.Truncated || len(limited.Results) != 2 {
		t.Errorf("limit %+v", limited)
	}
}

// TestExplorerNameIndexAgainstClickHouse builds the index from the local
// ClickHouse through the manager and searches it from memory.
func TestExplorerNameIndexAgainstClickHouse(t *testing.T) {
	explorerFixture(t)
	fixtureScope := core.IndexScope{Databases: []string{"dbpad_explorer_fx", "dbpad_explorer_other"}}
	profile := testProfile(t, false)
	manager := coretest.NewManager(t, Open, profile)
	ctx := context.Background()
	var result core.SearchResult
	var err error
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if result, err = manager.SearchNames(ctx, profile.ID, core.SearchRequest{Query: "events", Scope: fixtureScope}); err != nil {
			t.Fatal(err)
		}
		if result.IndexState == core.IndexReady {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if result.IndexState != core.IndexReady {
		t.Fatalf("index not ready: %+v", result)
	}
	search := func(request core.SearchRequest) []core.SearchHit {
		t.Helper()
		request.Scope = fixtureScope
		found, err := manager.SearchNames(ctx, profile.ID, request)
		if err != nil {
			t.Fatal(err)
		}
		return found.Results
	}
	hits := search(core.SearchRequest{Query: "EVENTS"})
	var hitNames []string
	for _, hit := range hits {
		hitNames = append(hitNames, hit.Database+"."+hit.Name)
	}
	if len(hits) < 6 || hits[0].Name != "events" || hits[0].Database != "dbpad_explorer_fx" {
		t.Errorf("ranking: exact match first: %v", hitNames)
	}
	if scoped := search(core.SearchRequest{Query: "events", Database: "dbpad_explorer_other"}); len(scoped) != 1 || scoped[0].Name != "other_events" {
		t.Errorf("database scope %+v", scoped)
	}
	if hits := search(core.SearchRequest{Query: "explorer_other.events"}); len(hits) != 1 {
		t.Errorf("db.name %+v", hits)
	}
	if hits := search(core.SearchRequest{Query: "events", Kinds: []core.ObjectKind{core.ObjectDictionary}}); len(hits) != 1 || hits[0].Kind != core.ObjectDictionary {
		t.Errorf("kind dictionary %+v", hits)
	}
	if hits := search(core.SearchRequest{Query: "fx_double"}); len(hits) != 1 || hits[0].Kind != core.ObjectFunction || hits[0].Database != "" {
		t.Errorf("udf %+v", hits)
	}
	if hits := search(core.SearchRequest{Query: "numbers"}); len(hits) != 0 {
		t.Errorf("system tables are not indexed: %+v", hits)
	}
	if hits := search(core.SearchRequest{Query: ".inner"}); len(hits) != 0 {
		t.Errorf("inner tables are not indexed: %+v", hits)
	}
}

func TestExplorerDescribeAndDefinition(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()
	description, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "events", Kind: core.ObjectTable})
	if err != nil {
		t.Fatal(err)
	}
	columns := map[string]core.ColumnDescription{}
	for _, column := range description.Columns {
		columns[column.Name] = column
	}
	if len(description.Columns) != 4 || columns["id"].Comment != "identifier" || !columns["id"].IsPrimaryKey || !columns["id"].IsSortingKey ||
		!columns["day"].IsPartitionKey || !columns["label"].Nullable || columns["doubled"].DefaultKind != "MATERIALIZED" || columns["doubled"].Default != "id * 2" ||
		columns["id"].Ordinal != 1 {
		t.Errorf("columns %+v", description.Columns)
	}
	engine := description.Engine
	if engine == nil || engine.Engine != "MergeTree" || engine.PartitionKey != "toYYYYMM(day)" || engine.SortingKey != "id, day" || engine.PrimaryKey != "id, day" ||
		engine.TTL != "day + toIntervalYear(1)" && engine.TTL != "day + INTERVAL 1 YEAR" || engine.TotalRows == nil || *engine.TotalRows != 2 {
		t.Errorf("engine %+v", engine)
	}
	if description.Comment != "event table" || len(description.Indexes) != 1 || description.Indexes[0].Name != "label_idx" || !strings.Contains(description.Indexes[0].Definition, "bloom_filter") {
		t.Errorf("comment/indexes %+v", description)
	}
	if _, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "nope", Kind: core.ObjectTable}); err == nil {
		t.Error("missing table should fail")
	}
	if _, err := source.DescribeObject(ctx, core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "x", Kind: core.ObjectFunction}); err == nil {
		t.Error("describe function should fail")
	}

	for _, testCase := range []struct {
		ref      core.ObjectRef
		contains string
	}{
		{core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "events", Kind: core.ObjectTable}, "ENGINE = MergeTree"},
		{core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "events_view", Kind: core.ObjectView}, "CREATE VIEW dbpad_explorer_fx.events_view"},
		{core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "events_mv", Kind: core.ObjectMaterializedView}, "MATERIALIZED VIEW"},
		{core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "events_dict", Kind: core.ObjectDictionary}, "CREATE DICTIONARY"},
		{core.ObjectRef{Name: "dbpad_fx_double", Kind: core.ObjectFunction}, "CREATE FUNCTION dbpad_fx_double"},
	} {
		definition, err := source.ObjectDefinition(ctx, testCase.ref)
		if err != nil || definition.Approximate || !strings.Contains(definition.SQL, testCase.contains) {
			t.Errorf("%s: %v %+v", testCase.ref.Name, err, definition)
		}
	}
	if _, err := source.ObjectDefinition(ctx, core.ObjectRef{Schema: "dbpad_explorer_fx", Name: "x", Kind: core.ObjectSequence}); err == nil {
		t.Error("sequence definition should fail")
	}
}

func TestExplorerReadOnly(t *testing.T) {
	source := explorerFixture(t)
	// readonly=2 is applied on every explorer query; a write on the same pool context must fail.
	err := source.connection.Exec(source.explorerContext(context.Background(), nil, 5), "CREATE TABLE dbpad_explorer_fx.should_fail (x UInt8) ENGINE = Memory")
	if err == nil {
		t.Fatal("explorer context must be read-only")
	}
}
