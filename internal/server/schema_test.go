package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/source/pg"
	"dbpad/internal/store"
)

// fakeSchemaSource records the requests it receives.
type fakeSchemaSource struct {
	core.Source
	includeSystemSeen   bool
	objectsRequest      core.ObjectsRequest
	searchRequest       core.SearchRequest
	describeRef         core.ObjectRef
	definitionErr       error
	requestedDatabases  []string
	searchContextCancel bool
	foreignKeyCalls     int
}

func (fake *fakeSchemaSource) ListDatabases(ctx context.Context, includeSystem bool) ([]core.DatabaseInfo, error) {
	fake.includeSystemSeen = includeSystem
	return []core.DatabaseInfo{{Name: "a", IsDefault: true}, {Name: "b"}}, nil
}
func (fake *fakeSchemaSource) ListSchemas(ctx context.Context, includeSystem bool) ([]core.SchemaSummary, error) {
	return []core.SchemaSummary{{Name: "public", Counts: map[core.ObjectKind]int{core.ObjectTable: 2}}}, nil
}
func (fake *fakeSchemaSource) ListObjects(ctx context.Context, request core.ObjectsRequest) (core.ObjectsResult, error) {
	fake.objectsRequest = request
	return core.ObjectsResult{Schemas: []core.SchemaNode{{Name: "public", Objects: []core.SchemaObject{{Kind: core.ObjectTable, Name: "t"}}}}, Truncated: true}, nil
}
func (fake *fakeSchemaSource) Search(ctx context.Context, request core.SearchRequest) (core.SearchResult, error) {
	fake.searchRequest = request
	if request.Query == "boom" {
		return core.SearchResult{}, errors.New("connection refused")
	}
	return core.SearchResult{}, nil
}
func (fake *fakeSchemaSource) DescribeObject(ctx context.Context, ref core.ObjectRef) (core.ObjectDescription, error) {
	fake.describeRef = ref
	if ref.Name == "missing" {
		return core.ObjectDescription{}, fmt.Errorf("%w: missing", core.ErrObjectNotFound)
	}
	return core.ObjectDescription{Kind: ref.Kind, Schema: ref.Schema, Name: ref.Name}, nil
}
func (fake *fakeSchemaSource) ObjectDefinition(ctx context.Context, ref core.ObjectRef) (core.ObjectDefinition, error) {
	if ref.Kind == core.ObjectSequence {
		return core.ObjectDefinition{}, fmt.Errorf("%w: sequence", core.ErrUnsupportedObjectKind)
	}
	return core.ObjectDefinition{SQL: "CREATE X", Approximate: true}, nil
}

type fakeSchemaProvider struct {
	source        *fakeSchemaSource
	requestedFrom []string
	// recorded calls
	refreshedListing []string
	refreshedIndexes []string
	forgotten        []string
	indexSearch      core.SearchRequest
	refreshedScope   core.IndexScope
}

func (provider *fakeSchemaProvider) Databases(ctx context.Context, profileID string, includeSystem bool) (core.DatabasesResult, error) {
	if profileID == "nosupport" {
		return core.DatabasesResult{}, core.ErrSchemaNotSupported
	}
	databases, err := provider.source.ListDatabases(ctx, includeSystem)
	return core.DatabasesResult{Databases: databases, CachedAt: time.Unix(1700000000, 0)}, err
}

func (provider *fakeSchemaProvider) Schemas(ctx context.Context, profileID string, database string, includeSystem bool) (core.SchemasResult, error) {
	provider.requestedFrom = append(provider.requestedFrom, profileID+"/"+database)
	schemas, err := provider.source.ListSchemas(ctx, includeSystem)
	return core.SchemasResult{Schemas: schemas, CachedAt: time.Unix(1700000000, 0)}, err
}

func (provider *fakeSchemaProvider) Objects(ctx context.Context, profileID string, request core.ObjectsRequest) (core.ObjectsResult, error) {
	result, err := provider.source.ListObjects(ctx, request)
	result.CachedAt = time.Unix(1700000000, 0)
	return result, err
}

func (provider *fakeSchemaProvider) RefreshListing(ctx context.Context, profileID string, database string, schema string, includeSystem bool) (time.Time, error) {
	provider.refreshedListing = append(provider.refreshedListing, fmt.Sprintf("%s/%s/%s/%v", profileID, database, schema, includeSystem))
	return time.Unix(1700000500, 0).UTC(), nil
}

func (provider *fakeSchemaProvider) SearchNames(ctx context.Context, profileID string, request core.SearchRequest) (core.SearchResult, error) {
	if profileID != "ch" {
		return core.SearchResult{}, core.ErrNoNameIndex
	}
	provider.indexSearch = request
	return core.SearchResult{IndexState: core.IndexBuilding, Progress: &core.IndexProgress{DatabasesDone: 3, DatabasesTotal: 10}}, nil
}

func (provider *fakeSchemaProvider) RefreshIndex(ctx context.Context, profileID string, scope core.IndexScope) error {
	if profileID != "ch" {
		return core.ErrNoNameIndex
	}
	if !scope.AllDatabases && len(scope.Databases) == 0 {
		return core.ErrIndexScopeRequired
	}
	provider.refreshedIndexes = append(provider.refreshedIndexes, profileID)
	provider.refreshedScope = scope
	return nil
}

func (provider *fakeSchemaProvider) ForgetProfile(profileID string) {
	provider.forgotten = append(provider.forgotten, profileID)
}

func (provider *fakeSchemaProvider) SchemaSource(ctx context.Context, profileID string, database string) (core.SchemaSource, error) {
	provider.requestedFrom = append(provider.requestedFrom, profileID+"/"+database)
	if profileID == "nosupport" {
		return nil, core.ErrSchemaNotSupported
	}
	return provider.source, nil
}

func newSchemaTestHandler(t *testing.T, runner QueryRunner, schemas SchemaProvider, profiles []core.Profile) http.Handler {
	t.Helper()
	historyStore, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = historyStore.Close() })
	return New(Config{
		Runner: runner, Schemas: schemas,
		ListProfiles: func() []core.Profile { return profiles },
		ProfileByID: func(profileID string) (core.Profile, bool) {
			for _, profile := range profiles {
				if profile.ID == profileID {
					return profile, true
				}
			}
			return core.Profile{}, false
		},
		History:     historyStore,
		StaticFiles: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
	})
}

func TestSchemaRoutes(t *testing.T) {
	fake := &fakeSchemaSource{}
	provider := &fakeSchemaProvider{source: fake}
	handler := newSchemaTestHandler(t, fakeRunner{}, provider, []core.Profile{
		{ID: "pg", Kind: core.KindPostgres}, {ID: "ch", Kind: core.KindClickHouse}, {ID: "nosupport", Kind: core.KindPostgres},
	})
	get := func(path string) (int, map[string]any) {
		t.Helper()
		response := send(handler, "GET", path, "", nil)
		var decoded map[string]any
		decodeRecorder(t, response, &decoded)
		return response.Code, decoded
	}

	status, body := get("/api/profiles/pg/databases?includeSystem=1")
	if status != 200 || len(body["databases"].([]any)) != 2 || !fake.includeSystemSeen {
		t.Errorf("databases %d %v", status, body)
	}
	if status, _ := get("/api/profiles/unknown/databases"); status != 404 {
		t.Errorf("unknown profile: %d", status)
	}
	if status, _ := get("/api/profiles/nosupport/databases"); status != 400 {
		t.Errorf("no explorer: %d", status)
	}
	if status, body := get("/api/profiles/pg/schemas?database=other"); status != 200 || body["schemas"].([]any)[0].(map[string]any)["counts"].(map[string]any)["table"].(float64) != 2 {
		t.Errorf("schemas %d %v", status, body)
	}
	if got := provider.requestedFrom[len(provider.requestedFrom)-1]; got != "pg/other" {
		t.Errorf("database not passed to the provider: %s", got)
	}

	if status, _ := get("/api/profiles/pg/objects?database=x"); status != 400 {
		t.Errorf("pg objects without schema: %d", status)
	}
	if status, _ := get("/api/profiles/ch/objects"); status != 400 {
		t.Errorf("ch objects without database: %d", status)
	}
	if status, _ := get("/api/profiles/ch/objects?database=d&limit=abc"); status != 400 {
		t.Errorf("bad limit: %d", status)
	}
	status, body = get("/api/profiles/pg/objects?database=x&schema=public&includeSystem=1&limit=999999")
	if status != 200 || body["truncated"] != true || fake.objectsRequest.Schema != "public" || !fake.objectsRequest.IncludeSystem || fake.objectsRequest.Limit != maxObjectLimit {
		t.Errorf("objects %d %v %+v", status, body, fake.objectsRequest)
	}
	if status, _ := get("/api/profiles/ch/objects?database=d"); status != 200 || fake.objectsRequest.Database != "d" {
		t.Errorf("ch objects: %d %+v", status, fake.objectsRequest)
	}

	if status, _ := get("/api/profiles/pg/search"); status != 400 {
		t.Errorf("search without q: %d", status)
	}
	if status, _ := get("/api/profiles/pg/search?q=a&kinds=table,bogus"); status != 400 {
		t.Errorf("bad kinds: %d", status)
	}
	status, body = get("/api/profiles/pg/search?q=" + url.QueryEscape("my_tab%") + "&database=d&kinds=table,view&limit=7")
	results, isList := body["results"].([]any)
	if status != 200 || !isList || len(results) != 0 || body["truncated"] != false {
		t.Errorf("search %d %v", status, body)
	}
	if fake.searchRequest.Query != "my_tab%" || fake.searchRequest.Database != "d" || fake.searchRequest.Limit != 7 ||
		len(fake.searchRequest.Kinds) != 2 || fake.searchRequest.Kinds[1] != core.ObjectView {
		t.Errorf("search request %+v", fake.searchRequest)
	}
	if status, body := get("/api/profiles/pg/search?q=boom"); status != 502 || body["message"] != "connection refused" {
		t.Errorf("source error: %d %v", status, body)
	}

	status, _ = get("/api/profiles/pg/object?schema=public&name=t&kind=table")
	if status != 200 || fake.describeRef.Name != "t" || fake.describeRef.Kind != core.ObjectTable {
		t.Errorf("object %d %+v", status, fake.describeRef)
	}
	get("/api/profiles/pg/object?schema=public&name=f&kind=function&arguments=" + url.QueryEscape("a integer, b text"))
	if fake.describeRef.Arguments != "a integer, b text" {
		t.Errorf("arguments %+v", fake.describeRef)
	}
	if status, _ := get("/api/profiles/pg/object?schema=public&name=missing&kind=table"); status != 404 {
		t.Errorf("not found: %d", status)
	}
	if status, _ := get("/api/profiles/pg/object?schema=public&kind=table"); status != 400 {
		t.Errorf("missing name: %d", status)
	}
	if status, _ := get("/api/profiles/pg/object?schema=public&name=t&kind=nonsense"); status != 400 {
		t.Errorf("bad kind: %d", status)
	}
	if status, body := get("/api/profiles/pg/definition?schema=public&name=t&kind=table"); status != 200 || body["sql"] != "CREATE X" || body["approximate"] != true {
		t.Errorf("definition %d %v", status, body)
	}
	if status, _ := get("/api/profiles/pg/definition?schema=public&name=s&kind=sequence"); status != 422 {
		t.Errorf("unsupported kind: %d", status)
	}
}

func TestSchemaRoutesWithoutProvider(t *testing.T) {
	handler := newSchemaTestHandler(t, fakeRunner{}, nil, []core.Profile{{ID: "pg", Kind: core.KindPostgres}})
	if response := send(handler, "GET", "/api/profiles/pg/databases", "", nil); response.Code != 400 {
		t.Errorf("status %d", response.Code)
	}
}

// TestExplorerDoesNotUseTabSession runs the explorer endpoints while a tab has
// an open transaction with SET LOCAL, and checks the tab is untouched.
func TestExplorerDoesNotUseTabSession(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	profile := core.Profile{ID: "rw", Name: "rw", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	manager := core.NewManager(map[core.Kind]core.Opener{core.KindPostgres: pg.Open}, coretest.NoSecrets{},
		func(profileID string) (core.Profile, bool) { return profile, profileID == profile.ID })
	t.Cleanup(manager.CloseAll)
	handler := newSchemaTestHandler(t, manager, manager, []core.Profile{profile})

	runQueryLines(t, handler, "explorer-tab", "rw", "begin")
	runQueryLines(t, handler, "explorer-tab", "rw", "set local statement_timeout = '123s'")
	_, before := runQueryLines(t, handler, "explorer-tab", "rw", "select pg_backend_pid() as pid, current_setting('statement_timeout') as timeout")
	tabRow := before[1]["rows"].([]any)[0].([]any)
	if tabRow[1] != "123s" {
		t.Fatalf("SET LOCAL not applied: %v", tabRow)
	}

	for _, path := range []string{
		"/api/profiles/rw/databases", "/api/profiles/rw/schemas", "/api/profiles/rw/objects?schema=public",
		"/api/profiles/rw/search?q=pg", "/api/profiles/rw/schemas?database=template1", "/api/profiles/rw/objects?database=template1&schema=public",
	} {
		if response := send(handler, "GET", path, "", nil); response.Code != 200 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
		}
	}

	_, after := runQueryLines(t, handler, "explorer-tab", "rw", "select pg_backend_pid() as pid, current_setting('statement_timeout') as timeout")
	afterRow := after[1]["rows"].([]any)[0].([]any)
	if afterRow[0] != tabRow[0] || afterRow[1] != "123s" {
		t.Errorf("tab session disturbed: before %v after %v", tabRow, afterRow)
	}
	// still inside the transaction: ROLLBACK works and reverts SET LOCAL
	runQueryLines(t, handler, "explorer-tab", "rw", "rollback")
	_, reverted := runQueryLines(t, handler, "explorer-tab", "rw", "select current_setting('statement_timeout')")
	if strings.Contains(string(mustJSON(reverted[1])), "123s") {
		t.Errorf("SET LOCAL survived rollback: %v", reverted[1])
	}
	manager.CloseProfile("rw")
}

func mustJSON(value any) []byte {
	encoded, _ := json.Marshal(value)
	return encoded
}

func TestSchemaIndexAndRefreshRoutes(t *testing.T) {
	fake := &fakeSchemaSource{}
	provider := &fakeSchemaProvider{source: fake}
	handler := newSchemaTestHandler(t, fakeRunner{}, provider, []core.Profile{{ID: "pg", Kind: core.KindPostgres}, {ID: "ch", Kind: core.KindClickHouse}})

	// ClickHouse search is answered from the name index, with its state.
	response := send(handler, "GET", "/api/profiles/ch/search?q=events&database=d&kinds=table&limit=5", "", nil)
	var body map[string]any
	decodeRecorder(t, response, &body)
	progress, _ := body["progress"].(map[string]any)
	if response.Code != 200 || body["indexState"] != "building" || progress["databasesDone"] != 3.0 || progress["databasesTotal"] != 10.0 ||
		provider.indexSearch.Query != "events" || provider.indexSearch.Database != "d" || provider.indexSearch.Limit != 5 {
		t.Errorf("index search %d %v %+v", response.Code, body, provider.indexSearch)
	}
	if results, isList := body["results"].([]any); !isList || len(results) != 0 {
		t.Errorf("results must be [] not null: %v", body["results"])
	}

	// The selected databases travel as databases=a,b (comma-separated and/or repeated) or allDatabases=1.
	send(handler, "GET", "/api/profiles/ch/search?q=x&databases=a,%20b&databases=c,,a", "", nil)
	if got := provider.indexSearch.Scope; got.AllDatabases || strings.Join(got.Databases, "|") != "a|b|c" {
		t.Errorf("databases scope parsed as %+v", got)
	}
	send(handler, "GET", "/api/profiles/ch/search?q=x&allDatabases=1", "", nil)
	if got := provider.indexSearch.Scope; !got.AllDatabases || len(got.Databases) != 0 {
		t.Errorf("allDatabases scope parsed as %+v", got)
	}
	if response := send(handler, "POST", "/api/profiles/ch/index/refresh", "", nil); response.Code != 400 || len(provider.refreshedIndexes) != 0 {
		t.Errorf("a refresh without databases must be rejected: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "POST", "/api/profiles/ch/index/refresh?databases=b", "", nil); response.Code != 202 || len(provider.refreshedIndexes) != 1 ||
		strings.Join(provider.refreshedScope.Databases, "|") != "b" {
		t.Errorf("index refresh %d %s %+v", response.Code, response.Body.String(), provider.refreshedScope)
	}
	if response := send(handler, "POST", "/api/profiles/pg/index/refresh", "", nil); response.Code != 202 || !strings.Contains(response.Body.String(), `"started":false`) {
		t.Errorf("pg index refresh is a no-op: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "POST", "/api/profiles/nope/index/refresh", "", nil); response.Code != 404 {
		t.Errorf("unknown profile: %d", response.Code)
	}

	response = send(handler, "POST", "/api/profiles/pg/refresh?database=x&schema=public&includeSystem=1", "", nil)
	decodeRecorder(t, response, &body)
	if response.Code != 200 || body["cachedAt"] != "2023-11-14T22:21:40Z" || provider.refreshedListing[0] != "pg/x/public/true" {
		t.Errorf("refresh %d %v %v", response.Code, body, provider.refreshedListing)
	}
	send(handler, "POST", "/api/profiles/ch/refresh", "", nil)
	if provider.refreshedListing[1] != "ch///false" {
		t.Errorf("refresh all: %v", provider.refreshedListing)
	}

	// listings carry cachedAt
	response = send(handler, "GET", "/api/profiles/pg/databases", "", nil)
	decodeRecorder(t, response, &body)
	if body["cachedAt"] == nil {
		t.Errorf("databases without cachedAt: %v", body)
	}
}

func TestPointsAtDifferentServer(t *testing.T) {
	base := core.Profile{ID: "p", Name: "a", Kind: core.KindClickHouse, Host: "h", Port: 1, Database: "d", User: "u"}
	renamed := base
	renamed.Name, renamed.Color, renamed.Prod = "b", "red", true
	if pointsAtDifferentServer(base, renamed) {
		t.Error("rename/color/prod must keep the cached metadata")
	}
	for _, changed := range []core.Profile{
		{ID: "p", Kind: core.KindPostgres, Host: "h", Port: 1, Database: "d", User: "u"},
		{ID: "p", Kind: core.KindClickHouse, Host: "other", Port: 1, Database: "d", User: "u"},
		{ID: "p", Kind: core.KindClickHouse, Host: "h", Port: 2, Database: "d", User: "u"},
		{ID: "p", Kind: core.KindClickHouse, Host: "h", Port: 1, Database: "x", User: "u"},
		{ID: "p", Kind: core.KindClickHouse, Host: "h", Port: 1, Database: "d", User: "v"},
		{ID: "p", Kind: core.KindClickHouse, Host: "h", Port: 1, Database: "d", User: "u", TLS: true},
	} {
		if !pointsAtDifferentServer(base, changed) {
			t.Errorf("connection change not detected: %+v", changed)
		}
	}
}

func (fake *fakeSchemaSource) ForeignKeys(ctx context.Context, tableOID uint32) (core.ForeignKeys, error) {
	fake.foreignKeyCalls++
	return core.ForeignKeys{
		Outgoing: []core.OutgoingForeignKey{{ConstraintName: "fk", Columns: []core.ForeignKeyColumn{{Name: "a", Number: 1}},
			Target: core.ForeignKeyTable{Schema: "public", Table: "t", OID: tableOID, Columns: []string{"id"}}}},
		Incoming: []core.IncomingForeignKey{},
	}, nil
}

func TestForeignKeysRoute(t *testing.T) {
	fake := &fakeSchemaSource{}
	provider := &fakeSchemaProvider{source: fake}
	handler := newSchemaTestHandler(t, fakeRunner{}, provider, []core.Profile{
		{ID: "pg", Kind: core.KindPostgres}, {ID: "ch", Kind: core.KindClickHouse},
	})
	get := func(path string) (int, map[string]any) {
		t.Helper()
		response := send(handler, "GET", path, "", nil)
		var decoded map[string]any
		decodeRecorder(t, response, &decoded)
		return response.Code, decoded
	}
	if status, _ := get("/api/profiles/pg/foreign-keys?database=d"); status != 400 {
		t.Errorf("missing oid: %d", status)
	}
	if status, _ := get("/api/profiles/pg/foreign-keys?database=d&tableOid=abc"); status != 400 {
		t.Errorf("bad oid: %d", status)
	}
	if status, _ := get("/api/profiles/ch/foreign-keys?database=d&tableOid=5"); status != 422 {
		t.Errorf("clickhouse: %d", status)
	}
	if status, _ := get("/api/profiles/unknown/foreign-keys?tableOid=5"); status != 404 {
		t.Errorf("unknown profile: %d", status)
	}
	status, body := get("/api/profiles/pg/foreign-keys?database=d&tableOid=5")
	if status != 200 || len(body["outgoing"].([]any)) != 1 || len(body["incoming"].([]any)) != 0 {
		t.Fatalf("foreign keys %d %v", status, body)
	}
	get("/api/profiles/pg/foreign-keys?database=d&tableOid=5")
	if fake.foreignKeyCalls != 1 {
		t.Errorf("second call must be cached, source called %d times", fake.foreignKeyCalls)
	}
	get("/api/profiles/pg/foreign-keys?database=other&tableOid=5")
	if fake.foreignKeyCalls != 2 {
		t.Errorf("another database has its own entry: %d", fake.foreignKeyCalls)
	}
	// refreshing database d clears d only
	send(handler, "POST", "/api/profiles/pg/refresh?database=d&schema=public", "", nil)
	get("/api/profiles/pg/foreign-keys?database=d&tableOid=5")
	get("/api/profiles/pg/foreign-keys?database=other&tableOid=5")
	if fake.foreignKeyCalls != 3 {
		t.Errorf("refresh of d must re-read d only: %d", fake.foreignKeyCalls)
	}
}
