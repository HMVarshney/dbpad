package core

import (
	"container/heap"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

// Name index. On servers with ~200,000 tables a server-wide system.tables
// query is far too slow to run per keystroke, so for ClickHouse the manager
// keeps, per profile, an in-memory index of object names (database, kind,
// name, engine) built from one cheap per-database query each, persisted in the
// local store and searched from memory.
//
// Nothing refreshes automatically, and only the databases the user selected
// are ever fetched: a search names the databases it covers (IndexScope), builds
// just those that have no saved slice, and searches just those. Saved slices of
// databases that are not requested stay on disk, unused. Saved slices are never
// re-read until the user asks for a refresh of the requested set.

// Index states reported with search results.
const (
	IndexReady    = "ready"    // an index exists (built or loaded from the local cache)
	IndexBuilding = "building" // a build is running; results come from a partial index
	IndexNone     = "none"     // nothing indexed (yet, or the build found nothing)
)

// ErrNoNameIndex is returned by SearchNames for sources that search their
// catalog directly (Postgres).
var ErrNoNameIndex = errors.New("this connection has no name index")

// ErrIndexScopeRequired is returned when a ClickHouse search or index refresh
// names no databases (and not allDatabases).
var ErrIndexScopeRequired = errors.New("databases or allDatabases is required")

// indexBuildConcurrency bounds the per-database queries of one build.
const indexBuildConcurrency = 4

// IndexEntry is one object name in the index.
type IndexEntry struct {
	// Database is "" for global objects (user-defined functions, config dictionaries).
	Database string
	Kind     ObjectKind
	Name     string
	Engine   string
}

// NameIndexSource is implemented by sources whose catalog is too big to scan
// per search. Both methods must query one database at a time with an equality
// filter on the database (ClickHouse: system.tables WHERE database = ?).
type NameIndexSource interface {
	SchemaSource
	// IndexDatabase returns the objects of one database (cheap columns only).
	IndexDatabase(ctx context.Context, database string) ([]IndexEntry, error)
	// IndexGlobal returns the objects that belong to no database.
	IndexGlobal(ctx context.Context) ([]IndexEntry, error)
}

// IndexSlice is the persisted part of the index for one database.
type IndexSlice struct {
	Database    string
	RefreshedAt time.Time
	Entries     []IndexEntry
}

// IndexScope names the databases an index search or refresh covers: the
// databases the user selected for the connection, or every database
// (AllDatabases, which still goes database by database). An empty scope is
// invalid: it must never silently mean "everything".
type IndexScope struct {
	Databases    []string
	AllDatabases bool
}

func (scope IndexScope) empty() bool { return !scope.AllDatabases && len(scope.Databases) == 0 }

// IndexStore persists index slices (internal/store implements it). A slice of
// a database with no tables is stored too, so "empty" is never refetched.
type IndexStore interface {
	LoadNameIndex(ctx context.Context, profileID string) ([]IndexSlice, error)
	SaveNameIndexSlice(ctx context.Context, profileID string, slice IndexSlice) error
	DeleteNameIndex(ctx context.Context, profileID string) error
}

// IndexProgress is how far a build is, counted over the requested databases
// only (plus the global functions/dictionaries slice).
type IndexProgress struct {
	DatabasesDone  int `json:"databasesDone"`
	DatabasesTotal int `json:"databasesTotal"`
}

// indexSlice is the in-memory part for one database. It is immutable once
// published. Entries are parallel arrays (no per-entry allocations); lowers
// shares its backing bytes with names when a name is already lowercase.
type indexSlice struct {
	database       string
	lowerDatabase  string
	refreshedAt    time.Time
	names          []string
	lowers         []string
	kinds          []uint8
	engineOrdinals []uint16
}

// nameIndex is one profile's index.
type nameIndex struct {
	mutex    sync.RWMutex
	slices   map[string]*indexSlice
	engines  []string // interned engine names; ordinals index into it
	building bool
	// buildGeneration tells a replaced (cancelled) build from the current one.
	buildGeneration int
	cancelBuild     context.CancelFunc
	// failures holds, per database ("" = global), the error of its last failed
	// fetch. A failed database is not fetched again by searches (the UI polls
	// while building, which would hammer the server); only a refresh clears it.
	failures map[string]string
	// pendingTargets are the databases ("" = global) the running build has not finished yet.
	pendingTargets map[string]bool

	// loadOnce loads the saved slices exactly once, before anyone searches.
	loadOnce sync.Once

	// storeMutex serializes persistence with drop, so a dropped index never
	// writes rows after the profile's rows were deleted.
	storeMutex sync.Mutex
	isDropped  bool
}

var kindOrdinals = func() map[ObjectKind]uint8 {
	ordinals := map[ObjectKind]uint8{}
	for ordinal, kind := range AllObjectKinds {
		ordinals[kind] = uint8(ordinal)
	}
	return ordinals
}()

func newNameIndex() *nameIndex {
	return &nameIndex{slices: map[string]*indexSlice{}, failures: map[string]string{}, pendingTargets: map[string]bool{}}
}

// engineOrdinal interns an engine name; the caller holds index.mutex for writing.
func (index *nameIndex) engineOrdinal(engineName string) uint16 {
	for ordinal, known := range index.engines {
		if known == engineName {
			return uint16(ordinal)
		}
	}
	index.engines = append(index.engines, engineName)
	return uint16(len(index.engines) - 1)
}

// buildSlice converts entries to the compact form.
func (index *nameIndex) buildSlice(database string, refreshedAt time.Time, entries []IndexEntry) *indexSlice {
	slice := &indexSlice{
		database: database, lowerDatabase: strings.ToLower(database), refreshedAt: refreshedAt,
		names: make([]string, len(entries)), lowers: make([]string, len(entries)),
		kinds: make([]uint8, len(entries)), engineOrdinals: make([]uint16, len(entries)),
	}
	index.mutex.Lock()
	defer index.mutex.Unlock()
	for position, entry := range entries {
		slice.names[position] = entry.Name
		slice.lowers[position] = strings.ToLower(entry.Name)
		slice.kinds[position] = kindOrdinals[entry.Kind]
		slice.engineOrdinals[position] = index.engineOrdinal(entry.Engine)
	}
	return slice
}

func (index *nameIndex) publish(slice *indexSlice) {
	index.mutex.Lock()
	index.slices[slice.database] = slice
	index.mutex.Unlock()
}

// scopedView is what one search sees: only the slices of the requested
// databases, and state and progress computed over that set alone (never from
// whatever else is on disk or being built).
type scopedView struct {
	slices         []*indexSlice
	state          string
	indexedAt      time.Time
	indexError     string
	progress       IndexProgress
	missingFetches []string // requested, no slice yet, not failed before: to be built
}

// viewOf resolves wanted (database names, "" = global) against the index.
func (index *nameIndex) viewOf(wanted []string) scopedView {
	index.mutex.RLock()
	defer index.mutex.RUnlock()
	view := scopedView{progress: IndexProgress{DatabasesTotal: len(wanted)}}
	var failureNames []string
	stillFetching := false
	for _, database := range wanted {
		slice, exists := index.slices[database]
		_, failed := index.failures[database]
		pending := index.building && index.pendingTargets[database]
		stillFetching = stillFetching || pending
		if exists {
			view.slices = append(view.slices, slice)
			if !pending {
				view.progress.DatabasesDone++
			}
			if view.indexedAt.IsZero() || slice.refreshedAt.Before(view.indexedAt) {
				view.indexedAt = slice.refreshedAt
			}
		}
		switch {
		case failed:
			failureNames = append(failureNames, database)
		case !exists:
			view.missingFetches = append(view.missingFetches, database)
		}
	}
	if len(failureNames) > 0 {
		slices.Sort(failureNames)
		view.indexError = index.failures[failureNames[0]]
	}
	switch {
	case index.building && (stillFetching || len(view.missingFetches) > 0):
		view.state = IndexBuilding
	case len(view.slices) == 0:
		view.state = IndexNone
	default:
		view.state = IndexReady
	}
	return view
}

// searchCandidate is a match kept while selecting the best results.
type searchCandidate struct {
	rank     int8 // 0 exact, 1 prefix, 2 substring, 3 fuzzy (all words present, in order)
	slice    *indexSlice
	position int32
}

func (candidate searchCandidate) name() string { return candidate.slice.names[candidate.position] }

// candidateWorse reports whether left ranks after right: exact, prefix,
// substring; then shorter names; then database, then name.
func candidateWorse(left searchCandidate, right searchCandidate) bool {
	if left.rank != right.rank {
		return left.rank > right.rank
	}
	leftName, rightName := left.name(), right.name()
	if len(leftName) != len(rightName) {
		return len(leftName) > len(rightName)
	}
	if left.slice.database != right.slice.database {
		return left.slice.database > right.slice.database
	}
	return leftName > rightName
}

// worstFirstHeap keeps the worst candidate at the root, so the best ones survive.
type worstFirstHeap []searchCandidate

func (candidates worstFirstHeap) Len() int { return len(candidates) }
func (candidates worstFirstHeap) Less(left int, right int) bool {
	return candidateWorse(candidates[left], candidates[right])
}
func (candidates worstFirstHeap) Swap(left int, right int) {
	candidates[left], candidates[right] = candidates[right], candidates[left]
}
func (candidates *worstFirstHeap) Push(item any) {
	*candidates = append(*candidates, item.(searchCandidate))
}
func (candidates *worstFirstHeap) Pop() any {
	previous := *candidates
	last := previous[len(previous)-1]
	*candidates = previous[:len(previous)-1]
	return last
}

// rankFuzzy is given to a name that contains every word of a multi-word query
// as a substring, in the order given but not necessarily adjoining (e.g. the
// query "insta campaign_details" reaches "instamart_ad_campaign_details"). It
// always ranks below exact, prefix and single-token substring matches.
const rankFuzzy int8 = 3

// searchSlices runs a request against slices: case-insensitive substring on
// the name; "database.name" also constrains the database (substring). A name
// part with more than one word (split on whitespace) instead matches
// fuzzily: every word must appear somewhere in the name, in that order but
// not necessarily adjoining, so typing a shorthand still finds it. Global entries
// (database "") only match unscoped searches.
func searchSlices(slices []*indexSlice, request SearchRequest) SearchResult {
	limit := request.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	databasePart, namePart := "", request.Query
	if dotIndex := strings.Index(request.Query, "."); dotIndex >= 0 {
		databasePart, namePart = request.Query[:dotIndex], request.Query[dotIndex+1:]
	}
	lowerDatabasePart, lowerName := strings.ToLower(databasePart), strings.ToLower(namePart)
	nameWords := strings.Fields(lowerName)
	fuzzy := len(nameWords) > 1
	var kindMask uint32
	for _, kind := range request.Kinds {
		kindMask |= 1 << kindOrdinals[kind]
	}

	kept := make(worstFirstHeap, 0, limit+2)
	for _, slice := range slices {
		scoped := request.Database != "" || databasePart != ""
		if slice.database == "" && scoped {
			continue
		}
		if request.Database != "" && slice.database != request.Database {
			continue
		}
		if databasePart != "" && !strings.Contains(slice.lowerDatabase, lowerDatabasePart) {
			continue
		}
		for position, lower := range slice.lowers {
			if kindMask != 0 && kindMask&(1<<slice.kinds[position]) == 0 {
				continue
			}
			var rank int8
			if fuzzy {
				if !allWordsPresent(lower, nameWords) {
					continue
				}
				rank = rankFuzzy
			} else {
				matchAt := strings.Index(lower, lowerName)
				if matchAt < 0 {
					continue
				}
				rank = 2
				switch {
				case len(lower) == len(lowerName):
					rank = 0
				case matchAt == 0:
					rank = 1
				}
			}
			candidate := searchCandidate{rank: rank, slice: slice, position: int32(position)}
			if len(kept) > limit {
				if !candidateWorse(kept[0], candidate) {
					continue
				}
				heap.Pop(&kept)
			}
			heap.Push(&kept, candidate)
		}
	}
	ordered := []searchCandidate(kept)
	slices2 := ordered
	slices2 = sortBestFirst(slices2)
	result := SearchResult{Results: make([]SearchHit, 0, len(slices2))}
	if len(slices2) > limit {
		slices2 = slices2[:limit]
		result.Truncated = true
	}
	for _, candidate := range slices2 {
		result.Results = append(result.Results, SearchHit{
			Database: candidate.slice.database, Schema: candidate.slice.database,
			Kind: AllObjectKinds[candidate.slice.kinds[candidate.position]], Name: candidate.name(),
		})
	}
	return result
}

// allWordsPresent reports whether every word occurs in name (case folding
// already done by the caller) in the order given, though not necessarily
// adjoining: each word is looked for only after where the previous one ended.
func allWordsPresent(name string, words []string) bool {
	cursor := 0
	for _, word := range words {
		at := strings.Index(name[cursor:], word)
		if at < 0 {
			return false
		}
		cursor += at + len(word)
	}
	return true
}

func sortBestFirst(candidates []searchCandidate) []searchCandidate {
	slices.SortFunc(candidates, func(left searchCandidate, right searchCandidate) int {
		switch {
		case candidateWorse(left, right):
			return 1
		case candidateWorse(right, left):
			return -1
		}
		return 0
	})
	return candidates
}

// SetMetadataStore enables persistence of name indexes and listing caches.
func (manager *Manager) SetMetadataStore(metadataStore MetadataStore) {
	manager.mutex.Lock()
	manager.metadataStore = metadataStore
	manager.mutex.Unlock()
}

func (manager *Manager) currentMetadataStore() MetadataStore {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	return manager.metadataStore
}

// nameIndexFor returns the profile's index with its saved slices loaded. It
// never starts a build: only SearchNames and RefreshIndex do, for the
// databases they were asked about.
func (manager *Manager) nameIndexFor(ctx context.Context, profileID string) *nameIndex {
	manager.mutex.Lock()
	index, exists := manager.nameIndexes[profileID]
	if !exists {
		index = newNameIndex()
		manager.nameIndexes[profileID] = index
	}
	metadataStore := manager.metadataStore
	manager.mutex.Unlock()

	index.loadOnce.Do(func() {
		if metadataStore == nil {
			return
		}
		storedSlices, err := metadataStore.LoadNameIndex(ctx, profileID)
		if err != nil {
			return
		}
		for _, stored := range storedSlices {
			index.publish(index.buildSlice(stored.Database, stored.RefreshedAt, stored.Entries))
		}
	})
	return index
}

// startIndexBuild fetches targets ("" = the global slice) in the background.
// Without replace, a running build is left alone (the next search starts what
// is still missing); with replace (a user refresh) it is cancelled first.
// Returns whether a build was started.
func (manager *Manager) startIndexBuild(profileID string, index *nameIndex, targets []string, replace bool) bool {
	index.mutex.Lock()
	if index.dropped() || (index.building && !replace) || len(targets) == 0 {
		index.mutex.Unlock()
		return false
	}
	if index.building && index.cancelBuild != nil {
		index.cancelBuild()
	}
	index.building = true
	index.pendingTargets = make(map[string]bool, len(targets))
	for _, target := range targets {
		index.pendingTargets[target] = true
	}
	index.buildGeneration++
	generation := index.buildGeneration
	buildCtx, cancelBuild := context.WithCancel(context.Background())
	index.cancelBuild = cancelBuild
	index.mutex.Unlock()
	go manager.runIndexBuild(buildCtx, profileID, index, generation, targets)
	return true
}

// dropped reports whether the profile's index was forgotten; the caller holds index.mutex.
func (index *nameIndex) dropped() bool {
	index.storeMutex.Lock()
	defer index.storeMutex.Unlock()
	return index.isDropped
}

// runIndexBuild fetches exactly targets, one query per database, with bounded
// concurrency. It never lists databases and never touches slices outside targets.
func (manager *Manager) runIndexBuild(buildCtx context.Context, profileID string, index *nameIndex, generation int, targets []string) {
	metadataStore := manager.currentMetadataStore()
	defer func() {
		index.mutex.Lock()
		if index.buildGeneration == generation {
			index.building = false
			index.pendingTargets = map[string]bool{}
		}
		index.mutex.Unlock()
	}()

	schemaSource, err := manager.SchemaSource(buildCtx, profileID, "")
	var indexSource NameIndexSource
	if err == nil {
		var supported bool
		if indexSource, supported = schemaSource.(NameIndexSource); !supported {
			err = ErrNoNameIndex
		}
	}
	if err != nil {
		if buildCtx.Err() == nil {
			index.mutex.Lock()
			for _, target := range targets {
				index.failures[target] = err.Error()
			}
			index.mutex.Unlock()
		}
		return
	}

	persist := func(slice *indexSlice, entries []IndexEntry) {
		if metadataStore == nil {
			return
		}
		index.storeMutex.Lock()
		defer index.storeMutex.Unlock()
		if index.isDropped || buildCtx.Err() != nil {
			return
		}
		_ = metadataStore.SaveNameIndexSlice(buildCtx, profileID, IndexSlice{Database: slice.database, RefreshedAt: slice.refreshedAt, Entries: entries})
	}
	fetchOne := func(target string) {
		var entries []IndexEntry
		var fetchErr error
		fetchErr = catchPanic("name index", func() (indexErr error) {
			if target == "" {
				entries, indexErr = indexSource.IndexGlobal(buildCtx)
			} else {
				entries, indexErr = indexSource.IndexDatabase(buildCtx, target)
			}
			return indexErr
		})
		if buildCtx.Err() != nil {
			return
		}
		if fetchErr != nil {
			index.mutex.Lock()
			index.failures[target] = fetchErr.Error()
			if index.buildGeneration == generation {
				delete(index.pendingTargets, target)
			}
			index.mutex.Unlock()
			return
		}
		slice := index.buildSlice(target, time.Now(), entries)
		index.publish(slice)
		persist(slice, entries)
		index.mutex.Lock()
		delete(index.failures, target)
		if index.buildGeneration == generation {
			delete(index.pendingTargets, target)
		}
		index.mutex.Unlock()
	}

	var waitGroup sync.WaitGroup
	slots := make(chan struct{}, indexBuildConcurrency)
	for _, target := range targets {
		if buildCtx.Err() != nil {
			break
		}
		slots <- struct{}{}
		waitGroup.Add(1)
		go func() {
			defer func() { <-slots; waitGroup.Done() }()
			fetchOne(target)
		}()
	}
	waitGroup.Wait()
}

// resolveScope returns the database names a scope covers. AllDatabases uses
// the database list: the cached listing for searches (no server query unless
// it was never read), a live read for refreshes.
func (manager *Manager) resolveScope(ctx context.Context, profileID string, scope IndexScope, live bool) ([]string, error) {
	if !scope.AllDatabases {
		return uniqueNames(scope.Databases), nil
	}
	var databases []DatabaseInfo
	if live {
		schemaSource, err := manager.SchemaSource(ctx, profileID, "")
		if err != nil {
			return nil, err
		}
		if databases, err = schemaSource.ListDatabases(ctx, false); err != nil {
			return nil, err
		}
	} else {
		result, err := manager.Databases(ctx, profileID, false)
		if err != nil {
			return nil, err
		}
		databases = result.Databases
	}
	names := make([]string, 0, len(databases))
	for _, database := range databases {
		names = append(names, database.Name)
	}
	return uniqueNames(names), nil
}

// uniqueNames drops empty and repeated names, keeping the order.
func uniqueNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	unique := make([]string, 0, len(names))
	for _, name := range names {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		unique = append(unique, name)
	}
	return unique
}

// SearchNames searches the profile's name index (ClickHouse) over the
// databases in request's scope only. Requested databases without a saved slice
// are built in the background (only those); a database that failed before is
// not retried until a refresh. Other kinds return ErrNoNameIndex (search their
// catalog directly). An empty scope is ErrIndexScopeRequired.
func (manager *Manager) SearchNames(ctx context.Context, profileID string, request SearchRequest) (SearchResult, error) {
	profile, found := manager.profileByID(profileID)
	if !found {
		return SearchResult{}, ErrUnknownProfile
	}
	if profile.Kind != KindClickHouse {
		return SearchResult{}, ErrNoNameIndex
	}
	scope := request.Scope
	if scope.empty() && request.Database != "" {
		scope = IndexScope{Databases: []string{request.Database}}
	}
	if scope.empty() {
		return SearchResult{}, ErrIndexScopeRequired
	}
	names, err := manager.resolveScope(ctx, profileID, scope, false)
	if err != nil {
		return SearchResult{}, err
	}
	index := manager.nameIndexFor(ctx, profileID)
	// The global slice (functions, config dictionaries) is part of every scope.
	wanted := append([]string{""}, names...)
	view := index.viewOf(wanted)
	if !request.SavedOnly && len(view.missingFetches) > 0 && manager.startIndexBuild(profileID, index, view.missingFetches, false) {
		view = index.viewOf(wanted)
	}
	result := searchSlices(view.slices, request)
	result.IndexState, result.IndexError = view.state, view.indexError
	if request.SavedOnly {
		for _, target := range view.missingFetches {
			if target != "" { // the slice of global objects is not a database
				result.MissingDatabases++
			}
		}
	}
	if !view.indexedAt.IsZero() {
		indexedAt := view.indexedAt
		result.IndexedAt = &indexedAt
	}
	if view.state == IndexBuilding {
		progress := view.progress
		result.Progress = &progress
	}
	return result, nil
}

// RefreshIndex rebuilds the index slices of the requested databases (and the
// global slice) in the background and drops their cached listings, plus the
// database list; other databases are left alone. The user asked for it;
// nothing calls this automatically. A running build is replaced.
func (manager *Manager) RefreshIndex(ctx context.Context, profileID string, scope IndexScope) error {
	profile, found := manager.profileByID(profileID)
	if !found {
		return ErrUnknownProfile
	}
	if profile.Kind != KindClickHouse {
		return ErrNoNameIndex
	}
	if scope.empty() {
		return ErrIndexScopeRequired
	}
	names, err := manager.resolveScope(ctx, profileID, scope, true)
	if err != nil {
		return err
	}
	if metadataStore := manager.currentMetadataStore(); metadataStore != nil {
		_ = metadataStore.DeleteListings(ctx, profileID, "", "")
		for _, name := range names {
			_ = metadataStore.DeleteDatabaseListings(ctx, profileID, name)
		}
	}
	index := manager.nameIndexFor(ctx, profileID)
	targets := append([]string{""}, names...)
	index.mutex.Lock()
	for _, target := range targets {
		delete(index.failures, target)
	}
	index.mutex.Unlock()
	manager.startIndexBuild(profileID, index, targets, true)
	return nil
}

// noteListing replaces one database's slice with a complete objects listing
// (read live on a cache miss or an explicit refresh). It does nothing when the
// profile has no index yet.
func (manager *Manager) noteListing(profileID string, database string, objects []SchemaObject) {
	manager.mutex.Lock()
	index, exists := manager.nameIndexes[profileID]
	manager.mutex.Unlock()
	if !exists || database == "" {
		return
	}
	entries := make([]IndexEntry, 0, len(objects))
	for _, object := range objects {
		entries = append(entries, IndexEntry{Database: database, Kind: object.Kind, Name: object.Name, Engine: object.Engine})
	}
	slice := index.buildSlice(database, time.Now(), entries)
	index.publish(slice)
	index.mutex.Lock()
	delete(index.failures, database)
	index.mutex.Unlock()
	if metadataStore := manager.currentMetadataStore(); metadataStore != nil {
		index.storeMutex.Lock()
		defer index.storeMutex.Unlock()
		if !index.isDropped {
			_ = metadataStore.SaveNameIndexSlice(context.Background(), profileID, IndexSlice{Database: database, RefreshedAt: slice.refreshedAt, Entries: entries})
		}
	}
}

// dropNameIndexes cancels running builds and forgets the in-memory indexes of
// profiles for which matches is true.
func (manager *Manager) dropNameIndexes(matches func(profileID string) bool) {
	manager.mutex.Lock()
	var dropped []*nameIndex
	for profileID, index := range manager.nameIndexes {
		if matches(profileID) {
			dropped = append(dropped, index)
			delete(manager.nameIndexes, profileID)
		}
	}
	manager.mutex.Unlock()
	for _, index := range dropped {
		index.storeMutex.Lock()
		index.isDropped = true
		index.storeMutex.Unlock()
		index.mutex.Lock()
		if index.cancelBuild != nil {
			index.cancelBuild()
		}
		index.mutex.Unlock()
	}
}

// ForgetProfile closes everything of a profile and deletes its persisted index
// and listing caches (an edited or deleted profile may now point elsewhere).
func (manager *Manager) ForgetProfile(profileID string) {
	manager.CloseProfile(profileID)
	if metadataStore := manager.currentMetadataStore(); metadataStore != nil {
		_ = metadataStore.DeleteNameIndex(context.Background(), profileID)
		_ = metadataStore.DeleteAllListings(context.Background(), profileID)
	}
}
