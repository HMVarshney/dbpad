package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sync"
	"time"
)

// SecretStore returns the password for a profile ("" when none is stored).
type SecretStore interface {
	Password(profileID string) (string, error)
}

// Manager owns open sources, per-tab sessions and running statements.
//
// A source (connection pool) is kept per (profile, database), because both
// Postgres and ClickHouse bind the database to the connection. Each editor tab
// gets its own session on that source, so a transaction or SET in one tab
// stays in that tab.
type Manager struct {
	openers     map[Kind]Opener
	secretStore SecretStore
	profileByID func(profileID string) (Profile, bool)

	mutex       sync.Mutex
	openSources map[sourceKey]Source
	sessions    map[string]*managedSession

	// Explorer: name indexes per profile and the local store behind them (see nameindex.go, listing.go).
	nameIndexes   map[string]*nameIndex
	metadataStore MetadataStore
}

type sourceKey struct {
	profileID string
	database  string
}

type managedSession struct {
	key     sourceKey
	session SQLSession
	// runningQueryID is the statement in flight ("" when idle).
	runningQueryID string
	cancelRunning  context.CancelFunc
}

var (
	// ErrUnknownProfile is returned when a profile ID is not configured.
	ErrUnknownProfile = errors.New("unknown profile")
	// ErrCancelled is returned by Run when the statement was cancelled.
	ErrCancelled = errors.New("query cancelled")
	// ErrSessionBusy is returned when a tab starts a statement while one runs.
	ErrSessionBusy = errors.New("a statement is already running in this tab")
	// ErrSessionLost is returned by a session whose connection dropped: any
	// open transaction was rolled back and SET values and temporary tables
	// are gone. The next run opens a fresh session.
	ErrSessionLost = errors.New("session reset: connection dropped; open transaction, SET values and temporary tables are gone")
	// ErrReadOnlyOverride is returned when a statement on a read-only profile
	// tries to switch read-only mode off.
	ErrReadOnlyOverride = errors.New("read-only profile: statements that change read-only mode are blocked")
)

// forceCancelDelay is how long Cancel waits for the server to stop a
// statement before dropping the connection (which also ends the session).
const forceCancelDelay = 5 * time.Second

// NewManager wires the openers of each module kind.
func NewManager(openers map[Kind]Opener, secretStore SecretStore, profileByID func(profileID string) (Profile, bool)) *Manager {
	return &Manager{
		openers:     openers,
		secretStore: secretStore,
		profileByID: profileByID,
		openSources: map[sourceKey]Source{},
		sessions:    map[string]*managedSession{},
		nameIndexes: map[string]*nameIndex{},
	}
}

func (manager *Manager) resolveKey(profileID string, database string) (sourceKey, Profile, error) {
	profile, found := manager.profileByID(profileID)
	if !found {
		return sourceKey{}, Profile{}, fmt.Errorf("%w: %s", ErrUnknownProfile, profileID)
	}
	if database == "" {
		database = profile.Database
	}
	if database == "" && profile.Kind == KindRedis {
		database = "0" // one client per database index; "" and "0" must share it
	}
	return sourceKey{profileID: profileID, database: database}, profile, nil
}

// Source returns the open source for a profile and database, opening it on
// first use. An empty database means the profile's default.
func (manager *Manager) Source(ctx context.Context, profileID string, database string) (Source, error) {
	key, profile, err := manager.resolveKey(profileID, database)
	if err != nil {
		return nil, err
	}
	manager.mutex.Lock()
	existingSource, alreadyOpen := manager.openSources[key]
	manager.mutex.Unlock()
	if alreadyOpen {
		return existingSource, nil
	}

	opener, supported := manager.openers[profile.Kind]
	if !supported {
		return nil, fmt.Errorf("no module for kind %q", profile.Kind)
	}
	password, err := manager.secretStore.Password(profileID)
	if err != nil {
		return nil, fmt.Errorf("read password for %s: %w", profile.Name, err)
	}
	openCtx, cancelOpen := context.WithTimeout(ctx, 15*time.Second)
	defer cancelOpen()
	openedSource, err := opener(openCtx, profile, password, key.database)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", profile.Name, err)
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if racedSource, openedMeanwhile := manager.openSources[key]; openedMeanwhile {
		_ = openedSource.Close()
		return racedSource, nil
	}
	manager.openSources[key] = openedSource
	return openedSource, nil
}

// KeyValueSource returns the open keyvalue source (Redis) for a profile and
// database index. An empty database means the profile's default.
func (manager *Manager) KeyValueSource(ctx context.Context, profileID string, database string) (KeyValueSource, error) {
	openedSource, err := manager.Source(ctx, profileID, database)
	if err != nil {
		return nil, err
	}
	keyValueSource, supported := openedSource.(KeyValueSource)
	if !supported {
		return nil, ErrKeyValueNotSupported
	}
	return keyValueSource, nil
}

// Run executes one statement in the session of a tab (sessionID), opening the
// session on first use. When the tab switches profile or database, its old
// session is closed (rolling back any open transaction) and a new one opened.
func (manager *Manager) Run(ctx context.Context, sessionID string, profileID string, database string, request QueryRequest, sink ResultSink) (QuerySummary, error) {
	if sessionID == "" || request.QueryID == "" {
		return QuerySummary{}, errors.New("session ID and query ID are required")
	}
	if request.RowCap <= 0 {
		request.RowCap = DefaultRowCap
	}
	key, _, err := manager.resolveKey(profileID, database)
	if err != nil {
		return QuerySummary{}, err
	}

	queryCtx, cancelQuery := context.WithCancel(ctx)
	defer cancelQuery()
	tabSession, err := manager.claimSession(ctx, sessionID, key, request.QueryID, cancelQuery)
	if err != nil {
		return QuerySummary{}, err
	}
	defer manager.releaseSession(sessionID, tabSession)

	startedAt := time.Now()
	var summary QuerySummary
	err = catchPanic("query", func() (queryErr error) {
		summary, queryErr = tabSession.session.Query(queryCtx, request, sink)
		return queryErr
	})
	if errors.Is(err, errPanicked) {
		// the session's state is unknown
		err = fmt.Errorf("%w. %w", err, ErrSessionLost)
	}
	summary.Duration = time.Since(startedAt)
	if errors.Is(err, ErrSessionLost) {
		manager.dropSession(sessionID, tabSession)
		return summary, err
	}
	if err != nil && ctx.Err() == nil {
		manager.mutex.Lock()
		cancelledByUser := tabSession.runningQueryID == "" // Cancel clears it
		manager.mutex.Unlock()
		if cancelledByUser {
			return summary, fmt.Errorf("%w: %v", ErrCancelled, err)
		}
	}
	return summary, err
}

// WithSession claims the tab's session exactly like Run does (so it fails with
// ErrSessionBusy while a statement runs) and calls use with it, keeping the
// session busy meanwhile. Edits use it to run on the tab's own connection.
func (manager *Manager) WithSession(ctx context.Context, sessionID string, profileID string, database string, use func(SQLSession) error) error {
	if sessionID == "" {
		return errors.New("session ID is required")
	}
	key, _, err := manager.resolveKey(profileID, database)
	if err != nil {
		return err
	}
	useCtx, cancelUse := context.WithCancel(ctx)
	defer cancelUse()
	tabSession, err := manager.claimSession(useCtx, sessionID, key, "edit", cancelUse)
	if err != nil {
		return err
	}
	defer manager.releaseSession(sessionID, tabSession)
	useErr := catchPanic("session use", func() error { return use(tabSession.session) })
	if errors.Is(useErr, ErrSessionLost) || errors.Is(useErr, errPanicked) {
		manager.dropSession(sessionID, tabSession)
	}
	return useErr
}

// errPanicked marks an error made from a panic.
var errPanicked = errors.New("dbpad hit an internal error (details in dbpad.log)")

// catchPanic turns a panic in work into an error: the webview's requests run in plain goroutines, so an uncaught one
// would end the whole app.
func catchPanic(operation string, work func() error) (err error) {
	defer func() {
		if panicValue := recover(); panicValue != nil {
			log.Printf("dbpad: panic in %s: %v\n%s", operation, panicValue, debug.Stack())
			err = fmt.Errorf("%w: %v", errPanicked, panicValue)
		}
	}()
	return work()
}

// claimSession returns the tab's session for key, marking it busy.
func (manager *Manager) claimSession(ctx context.Context, sessionID string, key sourceKey, queryID string, cancelQuery context.CancelFunc) (*managedSession, error) {
	manager.mutex.Lock()
	tabSession, exists := manager.sessions[sessionID]
	if exists && tabSession.cancelRunning != nil {
		manager.mutex.Unlock()
		return nil, ErrSessionBusy
	}
	if exists && tabSession.key != key {
		delete(manager.sessions, sessionID)
		_ = tabSession.session.Close()
		exists = false
	}
	if exists {
		tabSession.runningQueryID = queryID
		tabSession.cancelRunning = cancelQuery
		manager.mutex.Unlock()
		return tabSession, nil
	}
	manager.mutex.Unlock()

	openedSource, err := manager.Source(ctx, key.profileID, key.database)
	if err != nil {
		return nil, err
	}
	sqlSource, isSQL := openedSource.(SQLSource)
	if !isSQL {
		return nil, fmt.Errorf("profile %s does not support SQL", key.profileID)
	}
	openedSession, err := sqlSource.OpenSession(ctx)
	if err != nil {
		return nil, err
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if _, openedMeanwhile := manager.sessions[sessionID]; openedMeanwhile {
		_ = openedSession.Close()
		return nil, ErrSessionBusy
	}
	tabSession = &managedSession{key: key, session: openedSession, runningQueryID: queryID, cancelRunning: cancelQuery}
	manager.sessions[sessionID] = tabSession
	return tabSession, nil
}

func (manager *Manager) dropSession(sessionID string, tabSession *managedSession) {
	manager.mutex.Lock()
	if manager.sessions[sessionID] == tabSession {
		delete(manager.sessions, sessionID)
	}
	manager.mutex.Unlock()
	_ = tabSession.session.Close()
}

func (manager *Manager) releaseSession(sessionID string, tabSession *managedSession) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	tabSession.runningQueryID = ""
	tabSession.cancelRunning = nil
}

// Cancel stops a running statement on the server, keeping its session. If the
// server has not stopped it after forceCancelDelay, the client side is
// cancelled too, which drops the connection. Unknown IDs are ignored.
func (manager *Manager) Cancel(ctx context.Context, queryID string) error {
	manager.mutex.Lock()
	var runningSession *managedSession
	for _, tabSession := range manager.sessions {
		if tabSession.runningQueryID == queryID && tabSession.cancelRunning != nil {
			runningSession = tabSession
			break
		}
	}
	if runningSession == nil {
		manager.mutex.Unlock()
		return nil
	}
	runningSession.runningQueryID = "" // marks the statement as cancelled by the user
	forceCancel := runningSession.cancelRunning
	manager.mutex.Unlock()

	serverErr := runningSession.session.Cancel(ctx)
	if serverErr != nil {
		forceCancel()
		return serverErr
	}
	time.AfterFunc(forceCancelDelay, forceCancel)
	return nil
}

// CloseSession closes a tab's session; an open transaction is rolled back.
func (manager *Manager) CloseSession(sessionID string) {
	manager.mutex.Lock()
	tabSession, exists := manager.sessions[sessionID]
	delete(manager.sessions, sessionID)
	manager.mutex.Unlock()
	if exists {
		if tabSession.cancelRunning != nil {
			tabSession.cancelRunning()
		}
		_ = tabSession.session.Close()
	}
}

// CloseProfile closes every session and source of a profile.
func (manager *Manager) CloseProfile(profileID string) {
	manager.dropNameIndexes(func(indexProfileID string) bool { return indexProfileID == profileID })
	manager.closeWhere(func(key sourceKey) bool { return key.profileID == profileID })
}

// CloseAll closes every session and source.
func (manager *Manager) CloseAll() {
	manager.dropNameIndexes(func(string) bool { return true })
	manager.closeWhere(func(sourceKey) bool { return true })
}

func (manager *Manager) closeWhere(matches func(sourceKey) bool) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	for sessionID, tabSession := range manager.sessions {
		if matches(tabSession.key) {
			if tabSession.cancelRunning != nil {
				tabSession.cancelRunning()
			}
			_ = tabSession.session.Close()
			delete(manager.sessions, sessionID)
		}
	}
	for key, openSource := range manager.openSources {
		if matches(key) {
			_ = openSource.Close()
			delete(manager.openSources, key)
		}
	}
}
