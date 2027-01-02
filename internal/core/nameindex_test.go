package core_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/store"
)

// everyDatabase is the "All databases" scope (still fetched database by database).
var everyDatabase = core.IndexScope{AllDatabases: true}

func selected(databaseNames ...string) core.IndexScope {
	return core.IndexScope{Databases: databaseNames}
}

// fakeIndexSource is a ClickHouse-like source with a fixed catalog. It records
// every database whose system.tables rows were requested (IndexDatabase is the
// one place that runs `select ... from system.tables where database = ?`).
type fakeIndexSource struct {
	databaseNames []string
	tables        map[string][]core.IndexEntry
	global        []core.IndexEntry

	indexDatabaseCalls atomic.Int32
	indexGlobalCalls   atomic.Int32
	listObjectsCalls   atomic.Int32
	listDatabasesCalls atomic.Int32

	// blockedDatabases hold IndexDatabase until released (or the context ends).
	blockedMutex      sync.Mutex
	blockedDatabases  map[string]chan struct{}
	failingDatabases  map[string]bool
	fetchedMutex      sync.Mutex
	fetchedDatabases  []string
	sawCancelledBuild atomic.Bool
}

func (source *fakeIndexSource) Kind() core.Kind                 { return core.KindClickHouse }
func (source *fakeIndexSource) Capabilities() []core.Capability { return nil }
func (source *fakeIndexSource) Close() error                    { return nil }
func (source *fakeIndexSource) ServerVersion() string           { return "25.8.1" }
func (source *fakeIndexSource) VersionSupported() bool          { return true }
func (source *fakeIndexSource) ListSchemas(context.Context, bool) ([]core.SchemaSummary, error) {
	return nil, nil
}
func (source *fakeIndexSource) Search(context.Context, core.SearchRequest) (core.SearchResult, error) {
	return core.SearchResult{}, core.ErrScopeRequired
}
func (source *fakeIndexSource) DescribeObject(context.Context, core.ObjectRef) (core.ObjectDescription, error) {
	return core.ObjectDescription{}, nil
}
func (source *fakeIndexSource) ObjectDefinition(context.Context, core.ObjectRef) (core.ObjectDefinition, error) {
	return core.ObjectDefinition{}, nil
}

func (source *fakeIndexSource) ListDatabases(context.Context, bool) ([]core.DatabaseInfo, error) {
	source.listDatabasesCalls.Add(1)
	databases := make([]core.DatabaseInfo, len(source.databaseNames))
	for position, name := range source.databaseNames {
		databases[position] = core.DatabaseInfo{Name: name}
	}
	return databases, nil
}

func (source *fakeIndexSource) ListObjects(_ context.Context, request core.ObjectsRequest) (core.ObjectsResult, error) {
	source.listObjectsCalls.Add(1)
	node := core.SchemaNode{Name: request.Database, Objects: []core.SchemaObject{}}
	for _, entry := range source.tables[request.Database] {
		node.Objects = append(node.Objects, core.SchemaObject{Kind: entry.Kind, Name: entry.Name, Engine: entry.Engine})
	}
	return core.ObjectsResult{Schemas: []core.SchemaNode{node}}, nil
}

func (source *fakeIndexSource) IndexDatabase(ctx context.Context, database string) ([]core.IndexEntry, error) {
	source.indexDatabaseCalls.Add(1)
	source.fetchedMutex.Lock()
	source.fetchedDatabases = append(source.fetchedDatabases, database)
	source.fetchedMutex.Unlock()
	source.blockedMutex.Lock()
	release, blocked := source.blockedDatabases[database]
	failing := source.failingDatabases[database]
	source.blockedMutex.Unlock()
	if blocked {
		select {
		case <-release:
		case <-ctx.Done():
			source.sawCancelledBuild.Store(true)
			return nil, ctx.Err()
		}
	}
	if failing {
		return nil, errors.New("boom: " + database)
	}
	return source.tables[database], nil
}

func (source *fakeIndexSource) IndexGlobal(context.Context) ([]core.IndexEntry, error) {
	source.indexGlobalCalls.Add(1)
	return source.global, nil
}

// fetched returns the sorted databases system.tables was queried for.
func (source *fakeIndexSource) fetched() []string {
	source.fetchedMutex.Lock()
	defer source.fetchedMutex.Unlock()
	databases := slices.Clone(source.fetchedDatabases)
	slices.Sort(databases)
	return databases
}

func newFakeIndexSource() *fakeIndexSource {
	table := func(database string, name string) core.IndexEntry {
		return core.IndexEntry{Database: database, Kind: core.ObjectTable, Name: name, Engine: "MergeTree"}
	}
	return &fakeIndexSource{
		databaseNames: []string{"shop", "analytics", "Staging"},
		tables: map[string][]core.IndexEntry{
			"shop":      {table("shop", "events"), table("shop", "events_2024"), table("shop", "user_events"), table("shop", "orders"), {Database: "shop", Kind: core.ObjectView, Name: "events_view", Engine: "View"}},
			"analytics": {table("analytics", "Events"), table("analytics", "page_events_daily"), table("analytics", "100%_done"), table("analytics", "a_b")},
			"Staging":   {table("Staging", "events")},
		},
		global:           []core.IndexEntry{{Kind: core.ObjectFunction, Name: "events_fn"}},
		blockedDatabases: map[string]chan struct{}{},
		failingDatabases: map[string]bool{},
	}
}

func newIndexManager(t *testing.T, source *fakeIndexSource, metadataStore core.MetadataStore) *core.Manager {
	t.Helper()
	profile := core.Profile{ID: "ch", Name: "ch", Kind: core.KindClickHouse, Database: "default"}
	manager := core.NewManager(
		map[core.Kind]core.Opener{core.KindClickHouse: func(context.Context, core.Profile, string, string) (core.Source, error) { return source, nil }},
		coretest.NoSecrets{}, func(profileID string) (core.Profile, bool) { return profile, profileID == profile.ID })
	if metadataStore != nil {
		manager.SetMetadataStore(metadataStore)
	}
	t.Cleanup(manager.CloseAll)
	return manager
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	testStore, err := store.Open(filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testStore.Close() })
	return testStore
}

// waitForIndexState polls SearchNames (for scope) until the index reaches state.
func waitForIndexState(t *testing.T, manager *core.Manager, scope core.IndexScope, state string) core.SearchResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		result, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: scope})
		if err != nil {
			t.Fatal(err)
		}
		if result.IndexState == state {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatalf("index state %q, want %q", result.IndexState, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitForFetchCount waits until the source saw `count` per-database fetches.
func waitForFetchCount(t *testing.T, source *fakeIndexSource, count int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for source.indexDatabaseCalls.Load() < count && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// let a wrongly started extra fetch show up before the caller asserts
	time.Sleep(60 * time.Millisecond)
}

func hitNames(result core.SearchResult) []string {
	var names []string
	for _, hit := range result.Results {
		names = append(names, hit.Database+"."+hit.Name)
	}
	return names
}

func equalStrings(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for position := range left {
		if left[position] != right[position] {
			return false
		}
	}
	return true
}

func TestIndexSearchRanking(t *testing.T) {
	manager := newIndexManager(t, newFakeIndexSource(), nil)
	waitForIndexState(t, manager, everyDatabase, core.IndexReady)
	search := func(request core.SearchRequest) core.SearchResult {
		t.Helper()
		request.Scope = everyDatabase
		result, err := manager.SearchNames(context.Background(), "ch", request)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	// exact (shorter database name first on ties), then prefix by length, then substring by length
	want := []string{"Staging.events", "analytics.Events", "shop.events", ".events_fn", "shop.events_2024", "shop.events_view", "shop.user_events", "analytics.page_events_daily"}
	got := hitNames(search(core.SearchRequest{Query: "EVENTS"}))
	// ties on equal rank+length order by database name ("Staging" < "analytics" < "shop" byte-wise)
	if !equalStrings(got, want) {
		t.Errorf("ranking:\n got  %v\n want %v", got, want)
	}
	if got := hitNames(search(core.SearchRequest{Query: "events", Database: "shop"})); !equalStrings(got, []string{"shop.events", "shop.events_2024", "shop.events_view", "shop.user_events"}) {
		t.Errorf("database filter: %v", got)
	}
	if got := hitNames(search(core.SearchRequest{Query: "ana.events"})); !equalStrings(got, []string{"analytics.Events", "analytics.page_events_daily"}) {
		t.Errorf("database.name: %v", got)
	}
	if got := hitNames(search(core.SearchRequest{Query: "events", Kinds: []core.ObjectKind{core.ObjectView}})); !equalStrings(got, []string{"shop.events_view"}) {
		t.Errorf("kind filter: %v", got)
	}
	if got := hitNames(search(core.SearchRequest{Query: "events", Kinds: []core.ObjectKind{core.ObjectFunction}})); !equalStrings(got, []string{".events_fn"}) {
		t.Errorf("function kind: %v", got)
	}
	if got := hitNames(search(core.SearchRequest{Query: "%"})); !equalStrings(got, []string{"analytics.100%_done"}) {
		t.Errorf("literal percent: %v", got)
	}
	if got := hitNames(search(core.SearchRequest{Query: "a_b"})); !equalStrings(got, []string{"analytics.a_b"}) {
		t.Errorf("literal underscore: %v", got)
	}
	// multi-word fuzzy: every word must occur, in order, not necessarily adjoining.
	if got := hitNames(search(core.SearchRequest{Query: "user events"})); !equalStrings(got, []string{"shop.user_events"}) {
		t.Errorf("fuzzy multi-word: %v", got)
	}
	if got := hitNames(search(core.SearchRequest{Query: "page daily"})); !equalStrings(got, []string{"analytics.page_events_daily"}) {
		t.Errorf("fuzzy multi-word, gap between words: %v", got)
	}
	// a single-word substring match still outranks a fuzzy multi-word one.
	if got := hitNames(search(core.SearchRequest{Query: "events 2024"})); !equalStrings(got, []string{"shop.events_2024"}) {
		t.Errorf("fuzzy multi-word exact-ish: %v", got)
	}
	// words out of order (relative to the name) must not match.
	if got := hitNames(search(core.SearchRequest{Query: "daily page"})); len(got) != 0 {
		t.Errorf("fuzzy multi-word, wrong order: want no match, got %v", got)
	}
	limited := search(core.SearchRequest{Query: "events", Limit: 3})
	if !limited.Truncated || len(limited.Results) != 3 || limited.Results[0].Name != "events" {
		t.Errorf("limit: %+v", limited)
	}
	if exact := search(core.SearchRequest{Query: "orders"}); exact.Truncated || len(exact.Results) != 1 || exact.IndexedAt == nil || exact.Progress != nil {
		t.Errorf("ready state: %+v", exact)
	}
	if _, err := manager.SearchNames(context.Background(), "unknown", core.SearchRequest{Query: "x", Scope: everyDatabase}); err == nil {
		t.Error("unknown profile should fail")
	}
}

// A search fetches only the databases it names; the exact set of
// `system.tables where database = ?` queries is the fetched list.
func TestSearchFetchesOnlyTheSelectedDatabases(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, metadata)

	first := waitForIndexState(t, manager, selected("shop"), core.IndexReady)
	waitForFetchCount(t, source, 1)
	if got := source.fetched(); !equalStrings(got, []string{"shop"}) {
		t.Fatalf("selecting shop must query only shop, queried %v", got)
	}
	if source.listDatabasesCalls.Load() != 0 {
		t.Errorf("an explicit selection must not list databases: %d calls", source.listDatabasesCalls.Load())
	}
	if got := hitNames(first); !equalStrings(got, []string{"shop.events", ".events_fn", "shop.events_2024", "shop.events_view", "shop.user_events"}) {
		t.Errorf("hits must come from shop only (plus global functions): %v", got)
	}

	// Ticking analytics fetches only analytics; shop is not read again.
	both := waitForIndexState(t, manager, selected("shop", "analytics"), core.IndexReady)
	waitForFetchCount(t, source, 2)
	if got := source.fetched(); !equalStrings(got, []string{"analytics", "shop"}) {
		t.Fatalf("adding analytics must query only analytics, queried %v", got)
	}
	if len(both.Results) <= len(first.Results) {
		t.Errorf("analytics hits expected after ticking it: %v", hitNames(both))
	}

	// Unticking hides the hits, fetches nothing and keeps the saved slice.
	onlyAnalytics := waitForIndexState(t, manager, selected("analytics"), core.IndexReady)
	for _, hit := range onlyAnalytics.Results {
		if hit.Database == "shop" {
			t.Errorf("an unselected database must not be searched: %+v", hit)
		}
	}
	waitForFetchCount(t, source, 2)
	if got := source.fetched(); len(got) != 2 {
		t.Errorf("unticking must not fetch: %v", got)
	}
	saved, _ := metadata.LoadNameIndex(context.Background(), "ch")
	var savedDatabases []string
	for _, slice := range saved {
		savedDatabases = append(savedDatabases, slice.Database)
	}
	slices.Sort(savedDatabases)
	if !equalStrings(savedDatabases, []string{"", "analytics", "shop"}) {
		t.Errorf("saved slices: %v (Staging was never selected, shop stays on disk)", savedDatabases)
	}
	if source.indexGlobalCalls.Load() != 1 {
		t.Errorf("the global slice is read once: %d", source.indexGlobalCalls.Load())
	}
}

func TestAllDatabasesFetchesEveryDatabaseOneByOne(t *testing.T) {
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, openTestStore(t))
	waitForIndexState(t, manager, everyDatabase, core.IndexReady)
	waitForFetchCount(t, source, 3)
	if got := source.fetched(); !equalStrings(got, []string{"Staging", "analytics", "shop"}) {
		t.Errorf("allDatabases queries each database once, per database: %v", got)
	}
}

func TestEmptyScopeIsRejectedNotTreatedAsAll(t *testing.T) {
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, nil)
	if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events"}); !errors.Is(err, core.ErrIndexScopeRequired) {
		t.Errorf("search without a scope: %v", err)
	}
	if err := manager.RefreshIndex(context.Background(), "ch", core.IndexScope{}); !errors.Is(err, core.ErrIndexScopeRequired) {
		t.Errorf("refresh without a scope: %v", err)
	}
	// a single-database filter alone is its own scope
	if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Database: "shop"}); err != nil {
		t.Fatal(err)
	}
	waitForFetchCount(t, source, 1)
	if got := source.fetched(); !equalStrings(got, []string{"shop"}) {
		t.Errorf("fetched %v", got)
	}
}

func TestNothingIsFetchedUntilASearchOrRefresh(t *testing.T) {
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, openTestStore(t))
	// startup, profile lookups, listing reads: no index traffic
	if _, err := manager.Databases(context.Background(), "ch", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if source.indexDatabaseCalls.Load() != 0 || source.indexGlobalCalls.Load() != 0 {
		t.Errorf("no search, no index queries: %d database, %d global", source.indexDatabaseCalls.Load(), source.indexGlobalCalls.Load())
	}
}

func TestIndexIsBuiltOnceAndReusedAfterRestart(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, metadata)
	first := waitForIndexState(t, manager, everyDatabase, core.IndexReady)
	if len(first.Results) == 0 || source.indexDatabaseCalls.Load() != 3 {
		t.Fatalf("first build: %+v, %d database queries", first, source.indexDatabaseCalls.Load())
	}
	for range 5 {
		if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "x", Scope: everyDatabase}); err != nil {
			t.Fatal(err)
		}
	}
	if source.indexDatabaseCalls.Load() != 3 {
		t.Errorf("searching must not query the server: %d calls", source.indexDatabaseCalls.Load())
	}

	// "restart": new manager, new source counters, same store.
	restartedSource := newFakeIndexSource()
	restartedManager := newIndexManager(t, restartedSource, metadata)
	result, err := restartedManager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: everyDatabase})
	if err != nil {
		t.Fatal(err)
	}
	if result.IndexState != core.IndexReady || len(result.Results) != len(first.Results) || result.IndexedAt == nil ||
		!result.IndexedAt.Truncate(time.Millisecond).Equal(first.IndexedAt.Truncate(time.Millisecond)) {
		t.Errorf("restored: %+v (first indexedAt %v)", result, first.IndexedAt)
	}
	time.Sleep(50 * time.Millisecond)
	if restartedSource.indexDatabaseCalls.Load() != 0 || restartedSource.listDatabasesCalls.Load() != 0 {
		t.Errorf("a restored index must not be refreshed automatically: %d/%d calls", restartedSource.indexDatabaseCalls.Load(), restartedSource.listDatabasesCalls.Load())
	}

	// explicit refresh of everything rebuilds everything
	if err := restartedManager.RefreshIndex(context.Background(), "ch", everyDatabase); err != nil {
		t.Fatal(err)
	}
	waitForFetchCount(t, restartedSource, 3)
	if restartedSource.indexDatabaseCalls.Load() != 3 {
		t.Errorf("refresh of all should rebuild all databases: %d", restartedSource.indexDatabaseCalls.Load())
	}
}

// A refresh rebuilds only the requested databases.
func TestRefreshRebuildsOnlyTheRequestedDatabases(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, metadata)
	waitForIndexState(t, manager, everyDatabase, core.IndexReady)
	waitForFetchCount(t, source, 3)

	source.fetchedMutex.Lock()
	source.fetchedDatabases = nil
	source.fetchedMutex.Unlock()
	source.tables["shop"] = append(source.tables["shop"], core.IndexEntry{Database: "shop", Kind: core.ObjectTable, Name: "refreshed_events", Engine: "Memory"})
	if err := manager.RefreshIndex(context.Background(), "ch", selected("shop")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(source.fetched()) < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	if got := source.fetched(); !equalStrings(got, []string{"shop"}) {
		t.Errorf("refresh of shop must fetch only shop, fetched %v", got)
	}
	result := waitForIndexState(t, manager, selected("shop"), core.IndexReady)
	if !slices.Contains(hitNames(result), "shop.refreshed_events") {
		t.Errorf("refreshed slice not published: %v", hitNames(result))
	}
}

// An interrupted build is resumed by the next search, for the requested
// databases only, and only for the ones with no saved slice.
func TestInterruptedBuildIsResumedForTheRequestedSetOnly(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	source.blockedDatabases["shop"] = make(chan struct{})
	manager := newIndexManager(t, source, metadata)
	if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: everyDatabase}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if saved, _ := metadata.LoadNameIndex(context.Background(), "ch"); len(saved) >= 3 { // global + analytics + Staging
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	manager.CloseProfile("ch") // app quit / password change mid-build
	for !source.sawCancelledBuild.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !source.sawCancelledBuild.Load() {
		t.Fatal("CloseProfile must cancel a running build")
	}

	restartedSource := newFakeIndexSource()
	restartedManager := newIndexManager(t, restartedSource, metadata)
	// The saved databases are requested: nothing is fetched.
	waitForIndexState(t, restartedManager, selected("analytics", "Staging"), core.IndexReady)
	time.Sleep(60 * time.Millisecond)
	if restartedSource.indexDatabaseCalls.Load() != 0 {
		t.Fatalf("a resumed search for saved databases must not fetch: %v", restartedSource.fetched())
	}
	// Requesting the missing one fetches exactly it (not the saved ones).
	complete := waitForIndexState(t, restartedManager, selected("analytics", "Staging", "shop"), core.IndexReady)
	waitForFetchCount(t, restartedSource, 1)
	if got := restartedSource.fetched(); !equalStrings(got, []string{"shop"}) {
		t.Errorf("only the missing database may be fetched, got %v", got)
	}
	if !slices.Contains(hitNames(complete), "shop.events") {
		t.Errorf("resumed index lacks shop: %v", hitNames(complete))
	}
}

// A database whose fetch failed is not fetched again by later searches (the
// UI polls); a refresh clears the failure.
func TestFailedDatabaseIsNotRetriedBySearches(t *testing.T) {
	source := newFakeIndexSource()
	source.failingDatabases["analytics"] = true
	manager := newIndexManager(t, source, nil)
	scope := selected("shop", "analytics")
	var result core.SearchResult
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		if result, err = manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: scope}); err != nil {
			t.Fatal(err)
		}
		if result.IndexState == core.IndexReady && result.IndexError != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if result.IndexError == "" {
		t.Fatalf("the failure must be reported: %+v", result)
	}
	for range 5 {
		if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: scope}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := source.fetched(); !equalStrings(got, []string{"analytics", "shop"}) {
		t.Errorf("a failed database is fetched once, not per search: %v", got)
	}
	source.failingDatabases["analytics"] = false
	if err := manager.RefreshIndex(context.Background(), "ch", selected("analytics")); err != nil {
		t.Fatal(err)
	}
	healed := waitForIndexState(t, manager, scope, core.IndexReady)
	if healed.IndexError != "" || !slices.Contains(hitNames(healed), "analytics.Events") {
		t.Errorf("refresh retries a failed database: %+v", healed)
	}
}

// A database with no tables is indexed (and saved) as empty, never refetched.
func TestEmptyDatabaseIsNotRefetched(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	source.databaseNames = append(source.databaseNames, "default")
	manager := newIndexManager(t, source, metadata)
	scope := selected("default")
	waitForIndexState(t, manager, scope, core.IndexReady)
	waitForFetchCount(t, source, 1)
	for range 3 {
		if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "x", Scope: scope}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(60 * time.Millisecond)
	if got := source.fetched(); !equalStrings(got, []string{"default"}) {
		t.Errorf("empty database refetched: %v", got)
	}
	restartedSource := newFakeIndexSource()
	restartedManager := newIndexManager(t, restartedSource, metadata)
	waitForIndexState(t, restartedManager, scope, core.IndexReady)
	time.Sleep(60 * time.Millisecond)
	if restartedSource.indexDatabaseCalls.Load() != 0 {
		t.Errorf("a saved empty slice must survive a restart: %v", restartedSource.fetched())
	}
}

func TestPartialIndexWhileBuilding(t *testing.T) {
	source := newFakeIndexSource()
	release := make(chan struct{})
	source.blockedDatabases["shop"] = release
	manager := newIndexManager(t, source, nil)

	deadline := time.Now().Add(5 * time.Second)
	var partial core.SearchResult
	for time.Now().Before(deadline) {
		result, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: everyDatabase})
		if err != nil {
			t.Fatal(err)
		}
		if result.IndexState == core.IndexBuilding && result.Progress != nil && result.Progress.DatabasesDone >= 3 {
			partial = result
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if partial.IndexState != core.IndexBuilding || partial.Progress.DatabasesTotal != 4 {
		t.Fatalf("expected a partial building index (total counts the requested databases + global): %+v", partial)
	}
	for _, hit := range partial.Results {
		if hit.Database == "shop" {
			t.Errorf("blocked database must not be searchable yet: %+v", hit)
		}
	}
	if len(partial.Results) == 0 {
		t.Error("finished databases should already be searchable")
	}
	close(release)
	complete := waitForIndexState(t, manager, everyDatabase, core.IndexReady)
	foundShop := false
	for _, hit := range complete.Results {
		foundShop = foundShop || hit.Database == "shop"
	}
	if !foundShop {
		t.Errorf("complete index lacks shop: %v", hitNames(complete))
	}
}

// Progress counts only the requested databases, however many exist.
func TestProgressCountsOnlyTheRequestedDatabases(t *testing.T) {
	source := newFakeIndexSource()
	source.blockedDatabases["shop"] = make(chan struct{})
	manager := newIndexManager(t, source, nil)
	result, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: selected("shop")})
	if err != nil {
		t.Fatal(err)
	}
	if result.IndexState != core.IndexBuilding || result.Progress == nil || result.Progress.DatabasesTotal != 2 {
		t.Errorf("one selected database + the global slice = 2: %+v", result)
	}
}

func TestCloseProfileCancelsBuildAndForgetDeletesRows(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	source.blockedDatabases["shop"] = make(chan struct{})
	manager := newIndexManager(t, source, metadata)
	if _, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: everyDatabase}); err != nil {
		t.Fatal(err)
	}
	// wait for the non-blocked slices to be persisted
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if saved, _ := metadata.LoadNameIndex(context.Background(), "ch"); len(saved) >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	manager.CloseProfile("ch")
	deadline = time.Now().Add(5 * time.Second)
	for !source.sawCancelledBuild.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !source.sawCancelledBuild.Load() {
		t.Error("CloseProfile must cancel a running build")
	}
	if saved, _ := metadata.LoadNameIndex(context.Background(), "ch"); len(saved) == 0 {
		t.Error("CloseProfile keeps the persisted index")
	}
	if err := metadata.SaveListing(context.Background(), "ch", "shop", "", "objects", []byte("{}"), time.Now()); err != nil {
		t.Fatal(err)
	}
	manager.ForgetProfile("ch")
	if saved, _ := metadata.LoadNameIndex(context.Background(), "ch"); len(saved) != 0 {
		t.Errorf("ForgetProfile must delete index rows: %d left", len(saved))
	}
	if _, _, found, _ := metadata.LoadListing(context.Background(), "ch", "shop", "", "objects"); found {
		t.Error("ForgetProfile must delete cached listings")
	}
}

func TestLoadAllReadsPastACutListing(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, metadata)
	ctx := context.Background()
	cut := []byte(`{"schemas":[{"name":"shop","objects":[{"kind":"table","name":"a"}]}],"truncated":true}`)
	if err := metadata.SaveListing(ctx, "ch", "shop", "", "objects", cut, time.Now()); err != nil {
		t.Fatal(err)
	}
	if result, err := manager.Objects(ctx, "ch", core.ObjectsRequest{Database: "shop", Limit: 1}); err != nil || !result.Truncated || source.listObjectsCalls.Load() != 0 {
		t.Fatalf("a small request uses the cut cache: %v %+v", err, result)
	}
	all, err := manager.Objects(ctx, "ch", core.ObjectsRequest{Database: "shop", Limit: core.MaxObjectLimit})
	if err != nil || all.Truncated || len(all.Schemas[0].Objects) != 5 || source.listObjectsCalls.Load() != 1 {
		t.Fatalf("load all must read the server: %v %+v", err, all)
	}
}

func TestListingsAreCachedAndRefreshedOnlyOnRequest(t *testing.T) {
	metadata := openTestStore(t)
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, metadata)
	ctx := context.Background()

	first, err := manager.Objects(ctx, "ch", core.ObjectsRequest{Database: "shop"})
	if err != nil || len(first.Schemas[0].Objects) != 5 || first.CachedAt.IsZero() {
		t.Fatalf("first: %v %+v", err, first)
	}
	second, err := manager.Objects(ctx, "ch", core.ObjectsRequest{Database: "shop", Limit: 2})
	if err != nil || source.listObjectsCalls.Load() != 1 || !second.CachedAt.Equal(first.CachedAt) {
		t.Fatalf("second should come from the cache: %v calls=%d", err, source.listObjectsCalls.Load())
	}
	if len(second.Schemas[0].Objects) != 2 || !second.Truncated {
		t.Errorf("request limit applies to cached listing: %+v", second)
	}
	if _, err := manager.Databases(ctx, "ch", false); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Databases(ctx, "ch", false); err != nil || source.listDatabasesCalls.Load() != 1 {
		t.Errorf("databases cached: %v %d", err, source.listDatabasesCalls.Load())
	}

	// a restarted app with an unreachable server still serves the cache
	failingManager := core.NewManager(
		map[core.Kind]core.Opener{core.KindClickHouse: func(context.Context, core.Profile, string, string) (core.Source, error) {
			return nil, fmt.Errorf("server unreachable")
		}}, coretest.NoSecrets{},
		func(profileID string) (core.Profile, bool) {
			return core.Profile{ID: "ch", Kind: core.KindClickHouse}, profileID == "ch"
		})
	failingManager.SetMetadataStore(metadata)
	if cached, err := failingManager.Objects(ctx, "ch", core.ObjectsRequest{Database: "shop"}); err != nil || len(cached.Schemas[0].Objects) != 5 {
		t.Errorf("cached listing offline: %v %+v", err, cached)
	}
	if _, err := failingManager.Objects(ctx, "ch", core.ObjectsRequest{Database: "analytics"}); err == nil {
		t.Error("a cache miss needs the server")
	}

	waitForIndexState(t, manager, selected("shop"), core.IndexReady)
	// explicit refresh re-reads
	source.tables["shop"] = append(source.tables["shop"], core.IndexEntry{Database: "shop", Kind: core.ObjectTable, Name: "brand_new", Engine: "Memory"})
	if _, err := manager.RefreshListing(ctx, "ch", "shop", "", false); err != nil || source.listObjectsCalls.Load() != 2 {
		t.Fatalf("refresh: %v calls=%d", err, source.listObjectsCalls.Load())
	}
	refreshed, _ := manager.Objects(ctx, "ch", core.ObjectsRequest{Database: "shop"})
	if len(refreshed.Schemas[0].Objects) != 6 || source.listObjectsCalls.Load() != 2 {
		t.Errorf("after refresh: %d objects, %d calls", len(refreshed.Schemas[0].Objects), source.listObjectsCalls.Load())
	}
	// refreshing a listing also refreshes that database index slice
	if result, _ := manager.SearchNames(ctx, "ch", core.SearchRequest{Query: "brand_new", Scope: selected("shop")}); len(result.Results) != 1 {
		t.Errorf("index slice not refreshed with the listing: %+v", result)
	}
}

// While a refresh rebuilds slices that already exist, searches report "building"
// (so the UI polls until the new slices are in), with the old slices searchable.
func TestRefreshReportsBuildingWhileExistingSlicesAreRebuilt(t *testing.T) {
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, nil)
	waitForIndexState(t, manager, selected("shop"), core.IndexReady)
	release := make(chan struct{})
	source.blockedMutex.Lock()
	source.blockedDatabases["shop"] = release
	source.blockedMutex.Unlock()
	if err := manager.RefreshIndex(context.Background(), "ch", selected("shop")); err != nil {
		t.Fatal(err)
	}
	result, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: selected("shop")})
	if err != nil {
		t.Fatal(err)
	}
	if result.IndexState != core.IndexBuilding || len(result.Results) == 0 {
		t.Errorf("rebuilding: %+v", result)
	}
	close(release)
	waitForIndexState(t, manager, selected("shop"), core.IndexReady)
}

func TestSavedOnlySearchNeverReadsTheServer(t *testing.T) {
	source := newFakeIndexSource()
	manager := newIndexManager(t, source, openTestStore(t))
	savedOnly := func() core.SearchResult {
		t.Helper()
		result, err := manager.SearchNames(context.Background(), "ch", core.SearchRequest{Query: "events", Scope: selected("shop", "analytics"), SavedOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := savedOnly(); result.MissingDatabases != 2 || len(result.Results) != 0 || result.IndexState == core.IndexBuilding || len(source.fetched()) != 0 {
		t.Fatalf("nothing saved: %+v, fetched %v", result, source.fetched())
	}
	waitForIndexState(t, manager, selected("shop"), core.IndexReady)
	if result := savedOnly(); result.MissingDatabases != 1 || len(result.Results) == 0 || !equalStrings(source.fetched(), []string{"shop"}) {
		t.Fatalf("shop saved: %+v, fetched %v", result, source.fetched())
	}
}
