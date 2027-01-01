// Package aitools is what an AI tool can do with dbpad's connections: find and read tables, files and keys, on the
// connections the user opened to it. Every limit and the history of AI runs live here, whatever carries the calls
// (cmd/dbpad-mcp today).
package aitools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"dbpad/internal/core"
	"dbpad/internal/settings"
	"dbpad/internal/store"
)

const (
	defaultRows = 100
	maxRows     = 1000
	// maxCellBytes and defaultMaxResultBytes keep one answer from filling the model's context.
	maxCellBytes          = 2000
	defaultMaxResultBytes = 200_000
	maxTables             = 200

	statementTimeout = 30 * time.Second
	// cancelAllowance is what a statement gets on top of its server-side timeout before the connection is dropped.
	cancelAllowance = 15 * time.Second
	// maxRowsToRead is the largest ClickHouse scan.
	maxRowsToRead = 100_000_000
	// maxConcurrentCalls is across all connections.
	maxConcurrentCalls = 4
)

// ErrAccessOff is returned for a connection that is unknown or not opened to AI tools; the two look the same.
var ErrAccessOff = errors.New("no such connection, or AI access is off for it (dbpad: edit the connection, then turn on AI access)")

// ProfileRegistry is the part of *profiles.Registry used here.
type ProfileRegistry interface {
	Reload() error
	List() []core.Profile
	ByID(profileID string) (core.Profile, bool)
}

// SettingsReader reads settings.yaml.
type SettingsReader interface {
	Get() (settings.Settings, error)
}

// RunHistory records runs and finds earlier ones.
type RunHistory interface {
	AddHistory(ctx context.Context, entry store.HistoryEntry) (int64, error)
	FindHistory(ctx context.Context, filter store.HistoryFilter) ([]store.HistoryEntry, error)
}

// Config wires a Service.
type Config struct {
	Registry ProfileRegistry
	Settings SettingsReader
	// Passwords is the keychain; the service reads only what allowedSecrets lets through.
	Passwords core.SecretStore
	History   RunHistory
	Openers   map[core.Kind]core.Opener
	// MaxResultBytes limits the rows of one answer; 0 = the default.
	MaxResultBytes int
}

// Service answers the tool calls.
type Service struct {
	config    Config
	manager   *core.Manager
	callSlots chan struct{}

	accessMutex sync.Mutex
	// connectedAs is what each open connection was opened with, to drop it when the user changes the profile.
	connectedAs map[string]credentials
}

type credentials struct {
	profile  core.Profile
	password string
}

// New returns a service with its own connections: none are shared with the app's tabs.
func New(config Config) *Service {
	if config.MaxResultBytes <= 0 {
		config.MaxResultBytes = defaultMaxResultBytes
	}
	config.Passwords = allowedSecrets{keychain: config.Passwords, registry: config.Registry, settings: config.Settings}
	service := &Service{config: config, callSlots: make(chan struct{}, maxConcurrentCalls), connectedAs: map[string]credentials{}}
	// No metadata store: the app's cached listings belong to the main user, who may see more than the read-only one.
	service.manager = core.NewManager(config.Openers, readOnlySecrets{service}, service.readOnlyProfile)
	return service
}

// Close closes every connection.
func (service *Service) Close() { service.manager.CloseAll() }

// readOnlyProfile is the profile as AI tools connect to it: read-only whatever the app's own setting is, and as the
// read-only user when there is one.
func (service *Service) readOnlyProfile(profileID string) (core.Profile, bool) {
	profile, found := service.config.Registry.ByID(profileID)
	profile.ReadOnly = true
	if profile.ReadOnlyUser != "" {
		profile.User = profile.ReadOnlyUser
		profile.AWSProfile = "" // on S3 the read-only user is an access key, used instead of the AWS login
	}
	return profile, found
}

// readOnlySecrets returns the password of the user readOnlyProfile names.
type readOnlySecrets struct{ service *Service }

func (secretStore readOnlySecrets) Password(profileID string) (string, error) {
	profile, found := secretStore.service.config.Registry.ByID(profileID)
	if !found {
		return "", core.ErrUnknownProfile
	}
	if profile.ReadOnlyUser != "" {
		return secretStore.service.config.Passwords.Password(core.ReadOnlyUserSecretID(profileID))
	}
	return secretStore.service.config.Passwords.Password(profileID)
}

// toolsForKind is what an AI tool is told when it uses a tool of another kind of connection.
var toolsForKind = map[core.Kind]string{
	core.KindPostgres:   "a Postgres connection: use list_tables, describe_table and run_query",
	core.KindClickHouse: "a ClickHouse connection: use list_tables, describe_table and run_query",
	core.KindRedis:      "a Redis connection: use list_databases, list_keys and read_key",
	core.KindS3:         "an S3 connection: use list_files, describe_file, read_file and run_query",
}

// use authorizes a connection of one of the kinds and takes a call slot; release frees it.
func (service *Service) use(ctx context.Context, connection string, kinds ...core.Kind) (profile core.Profile, release func(), err error) {
	release, err = service.waitForSlot(ctx)
	if err != nil {
		return core.Profile{}, nil, err
	}
	profile, err = service.authorize(connection)
	if err == nil && !slices.Contains(kinds, profile.Kind) {
		err = fmt.Errorf("%s is %s", profile.Name, toolsForKind[profile.Kind])
	}
	if err != nil {
		release()
		return core.Profile{}, nil, err
	}
	return profile, release, nil
}

// recorded runs answer and keeps it in the history; answer completes the entry. A run that cannot be shown to the user
// is not answered.
func (service *Service) recorded(ctx context.Context, entry *store.HistoryEntry, answer func() error) error {
	entry.StartedAt, entry.Origin = time.Now(), store.OriginAI
	err := answer()
	entry.DurationMs = time.Since(entry.StartedAt).Milliseconds()
	if err != nil {
		entry.ErrorMessage = err.Error()
	}
	if _, historyErr := service.config.History.AddHistory(context.WithoutCancel(ctx), *entry); historyErr != nil {
		return errors.Join(fmt.Errorf("dbpad could not record this run in its history: %w", historyErr), err)
	}
	return err
}

// openedProfiles rereads the files the app writes, so a change there counts from the next call on.
func (service *Service) openedProfiles() ([]core.Profile, error) {
	if err := service.config.Registry.Reload(); err != nil {
		return nil, fmt.Errorf("read connections: %w", err)
	}
	currentSettings, err := service.config.Settings.Get()
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	openedProfiles := []core.Profile{}
	for _, profile := range service.config.Registry.List() {
		if core.SupportsAI(profile.Kind) && currentSettings.AllowsAI(profile.ID) {
			openedProfiles = append(openedProfiles, profile)
		}
	}
	return openedProfiles, nil
}

// findProfile finds a connection by ID, or else by name.
func findProfile(openedProfiles []core.Profile, connection string) (chosenProfile core.Profile, found bool) {
	for _, profile := range openedProfiles {
		if profile.ID == connection {
			return profile, true
		}
		if !found && strings.EqualFold(profile.Name, connection) {
			chosenProfile, found = profile, true
		}
	}
	return chosenProfile, found
}

var errNeedsReadOnlyUser = errors.New("AI access to a production connection needs a read-only user (dbpad: edit the connection)")

func lacksReadOnlyUser(profile core.Profile) bool { return profile.Prod && profile.ReadOnlyUser == "" }

// authorize returns the connection with this ID or name if AI tools may use it now.
func (service *Service) authorize(connection string) (core.Profile, error) {
	service.accessMutex.Lock()
	defer service.accessMutex.Unlock()
	openedProfiles, err := service.openedProfiles()
	if err != nil {
		return core.Profile{}, err
	}
	chosenProfile, found := findProfile(openedProfiles, connection)
	for profileID := range service.connectedAs {
		stillOpened := false
		for _, profile := range openedProfiles {
			stillOpened = stillOpened || profile.ID == profileID
		}
		if !stillOpened {
			service.disconnect(profileID)
		}
	}
	if !found {
		return core.Profile{}, ErrAccessOff
	}
	if lacksReadOnlyUser(chosenProfile) {
		service.disconnect(chosenProfile.ID)
		return core.Profile{}, errNeedsReadOnlyUser
	}
	password, err := readOnlySecrets{service}.Password(chosenProfile.ID)
	if err != nil {
		return core.Profile{}, fmt.Errorf("read the password of %s: %w", chosenProfile.Name, err)
	}
	current := credentials{profile: chosenProfile, password: password}
	if previous, connected := service.connectedAs[chosenProfile.ID]; connected && previous != current {
		service.disconnect(chosenProfile.ID)
	}
	service.connectedAs[chosenProfile.ID] = current
	return chosenProfile, nil
}

func (service *Service) disconnect(profileID string) {
	service.manager.CloseProfile(profileID)
	delete(service.connectedAs, profileID)
}

// waitForSlot bounds how many calls run at once; the returned function frees the slot.
func (service *Service) waitForSlot(ctx context.Context) (func(), error) {
	select {
	case service.callSlots <- struct{}{}:
		return func() { <-service.callSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// QueryInput is a statement to run or explain.
type QueryInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Database   string `json:"database,omitempty" jsonschema:"database to run in; empty = the connection's default. Ignored for S3"`
	SQL        string `json:"sql" jsonschema:"one statement that only reads, in the connection's SQL dialect"`
	MaxRows    int    `json:"maxRows,omitempty" jsonschema:"most rows to return, 1 to 1000; default 100"`
}

// ResultColumn is one column of a result.
type ResultColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// QueryResult is the answer to Query, Explain and the tools that page through keys, values and files.
type QueryResult struct {
	Connection string         `json:"connection"`
	Database   string         `json:"database,omitempty"`
	Columns    []ResultColumn `json:"columns"`
	Rows       [][]any        `json:"rows"`
	// Incomplete says what was left out; empty when the result is whole.
	Incomplete string `json:"incomplete,omitempty"`
	// Next continues a page of keys, values or files; empty at the end, or when this page did not fit whole.
	Next       string `json:"next,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// Query runs one reading statement.
func (service *Service) Query(ctx context.Context, input QueryInput) (QueryResult, error) {
	return service.run(ctx, input, false)
}

// Explain shows the plan of a query without running it.
func (service *Service) Explain(ctx context.Context, input QueryInput) (QueryResult, error) {
	input.MaxRows = maxRows
	return service.run(ctx, input, true)
}

func (service *Service) run(ctx context.Context, input QueryInput, explain bool) (QueryResult, error) {
	entry := store.HistoryEntry{ProfileID: input.Connection, Database: input.Database, Statement: input.SQL}
	if explain {
		entry.Statement = "EXPLAIN " + input.SQL
	}
	var result QueryResult
	err := service.recorded(ctx, &entry, func() (err error) {
		result, err = service.runAuthorized(ctx, input, explain, &entry)
		return err
	})
	if err != nil {
		return QueryResult{}, err
	}
	result.DurationMs = entry.DurationMs
	return result, nil
}

func (service *Service) runAuthorized(ctx context.Context, input QueryInput, explain bool, entry *store.HistoryEntry) (QueryResult, error) {
	profile, release, err := service.use(ctx, input.Connection, core.KindPostgres, core.KindClickHouse, core.KindS3)
	if err != nil {
		return QueryResult{}, err
	}
	defer release()
	if profile.Kind == core.KindS3 {
		input.Database = "" // the bucket is part of the connection; another name would only open it twice
	}
	database := input.Database
	if database == "" {
		database = profile.Database
	}
	entry.ProfileID, entry.Database = profile.ID, database

	rowCap := input.MaxRows
	if rowCap <= 0 {
		rowCap = defaultRows
	}
	rowCap = min(rowCap, maxRows)
	queryID := "dbpad-ai-" + uuid.NewString()
	// each call has a session of its own, so nothing it sets reaches the next
	defer service.manager.CloseSession(queryID)

	// When the caller gives up, stop the statement on the server instead of only dropping the connection.
	runCtx, cancelRun := context.WithTimeout(context.WithoutCancel(ctx), statementTimeout+cancelAllowance)
	defer cancelRun()
	stopWatching := context.AfterFunc(ctx, func() {
		cancelCtx, releaseCancel := context.WithTimeout(context.Background(), cancelAllowance)
		defer releaseCancel()
		_ = service.manager.Cancel(cancelCtx, queryID)
	})
	defer stopWatching()

	sink := &limitedSink{rows: [][]any{}, maxResultBytes: service.config.MaxResultBytes}
	summary, err := service.manager.Run(runCtx, queryID, profile.ID, input.Database, core.QueryRequest{QueryID: queryID, SQL: input.SQL, RowCap: rowCap,
		Guard: &core.QueryGuard{Timeout: statementTimeout, MaxRowsToRead: maxRowsToRead, Explain: explain}}, sink)
	if err != nil {
		return QueryResult{}, err
	}
	entry.RowsReturned = len(sink.rows)
	return QueryResult{Connection: profile.Name, Database: database, Columns: sink.columns, Rows: sink.rows,
		Incomplete: sink.incomplete(summary.Truncated, rowCap)}, nil
}
