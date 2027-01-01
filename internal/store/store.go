// Package store keeps dbpad's local state in SQLite: query history,
// cached listings and chats. It never stores secrets or parameter values.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the local SQLite database.
type Store struct {
	database *sql.DB
}

// HistoryEntry is one statement run.
type HistoryEntry struct {
	ID           int64     `json:"id"`
	ProfileID    string    `json:"profileId"`
	Database     string    `json:"database"`
	Statement    string    `json:"statement"`
	StartedAt    time.Time `json:"startedAt"`
	DurationMs   int64     `json:"durationMs"`
	RowsReturned int       `json:"rowsReturned"`
	RowsAffected int64     `json:"rowsAffected"`
	ErrorMessage string    `json:"errorMessage"`
	// Origin is "" for a run from the app and OriginAI for one by an AI tool.
	Origin string `json:"origin,omitempty"`
}

// OriginAI marks history entries of AI tools (dbpad-mcp).
const OriginAI = "ai"

const schema = `
create table if not exists history (
	id integer primary key autoincrement,
	profile_id text not null,
	database_name text not null,
	statement text not null,
	started_at integer not null,
	duration_ms integer not null,
	rows_returned integer not null,
	rows_affected integer not null,
	error_message text not null default ''
);
create index if not exists history_started_at on history (started_at desc);
`

// Open opens (and migrates) the store at path.
func Open(path string) (*Store, error) {
	database, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=secure_delete(1)")
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(schema); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("migrate store: %w", err)
	}
	if err := addColumn(database, "history", "origin", "text not null default ''"); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("migrate store (history origin): %w", err)
	}
	if _, err := database.Exec(metadataSchema); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("migrate store (explorer metadata): %w", err)
	}
	if _, err := database.Exec(chatSchema); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("migrate store (chats): %w", err)
	}
	for _, table := range []string{"chats", "chat_turns"} {
		if err := addColumn(database, table, "provider", "text not null default 'anthropic'"); err != nil {
			_ = database.Close()
			return nil, fmt.Errorf("migrate store (chat provider): %w", err)
		}
	}
	return &Store{database: database}, nil
}

// addColumn adds a column to a table an older dbpad made without it. The app and dbpad-mcp may open the store at the same
// moment, so losing that race is not an error.
func addColumn(database *sql.DB, table string, column string, definition string) error {
	hasColumn := func() (bool, error) {
		var columnCount int
		err := database.QueryRow(`select count(*) from pragma_table_info(?) where name = ?`, table, column).Scan(&columnCount)
		return columnCount > 0, err
	}
	if exists, err := hasColumn(); err != nil || exists {
		return err
	}
	_, alterErr := database.Exec(`alter table ` + table + ` add column ` + column + ` ` + definition)
	if alterErr == nil {
		return nil
	}
	if exists, err := hasColumn(); err == nil && exists {
		return nil
	}
	return alterErr
}

// Close closes the store.
func (store *Store) Close() error { return store.database.Close() }

// AddHistory records a run and returns its ID.
func (store *Store) AddHistory(ctx context.Context, entry HistoryEntry) (int64, error) {
	result, err := store.database.ExecContext(ctx,
		`insert into history (profile_id, database_name, statement, started_at, duration_ms, rows_returned, rows_affected, error_message, origin)
		 values (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ProfileID, entry.Database, entry.Statement, entry.StartedAt.UnixMilli(), entry.DurationMs,
		entry.RowsReturned, entry.RowsAffected, entry.ErrorMessage, entry.Origin)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// SearchHistory returns the newest runs whose statement contains searchText
// (all runs when empty), optionally for one profile.
func (store *Store) SearchHistory(ctx context.Context, profileID string, searchText string, limit int) ([]HistoryEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := store.database.QueryContext(ctx,
		`select id, profile_id, database_name, statement, started_at, duration_ms, rows_returned, rows_affected, error_message, origin
		 from history
		 where (? = '' or profile_id = ?) and (? = '' or instr(lower(statement), lower(?)) > 0)
		 order by started_at desc, id desc limit ?`,
		profileID, profileID, searchText, searchText, limit)
	if err != nil {
		return nil, err
	}
	return readHistory(rows)
}

// HistoryFilter narrows FindHistory; empty fields do not.
type HistoryFilter struct {
	// ProfileIDs are the connections to look at; none = no runs.
	ProfileIDs []string
	SearchText string
	Since      time.Time
	// Origins are values of HistoryEntry.Origin.
	Origins    []string
	OnlyFailed bool
	// BeforeID continues after the last run of an earlier answer.
	BeforeID int64
	Limit    int
}

// FindHistory returns the runs of some connections, the last recorded first.
func (store *Store) FindHistory(ctx context.Context, filter HistoryFilter) ([]HistoryEntry, error) {
	profileIDs, err := json.Marshal(append([]string{}, filter.ProfileIDs...))
	if err != nil {
		return nil, err
	}
	origins, err := json.Marshal(append([]string{}, filter.Origins...))
	if err != nil {
		return nil, err
	}
	sinceMillis := int64(0)
	if !filter.Since.IsZero() {
		sinceMillis = filter.Since.UnixMilli()
	}
	rows, err := store.database.QueryContext(ctx,
		`select id, profile_id, database_name, statement, started_at, duration_ms, rows_returned, rows_affected, error_message, origin
		 from history
		 where profile_id in (select value from json_each(?)) and (? = '' or instr(lower(statement), lower(?)) > 0) and started_at >= ?
		 and (? = 0 or origin in (select value from json_each(?))) and (not ? or error_message != '') and (? = 0 or id < ?)
		 order by id desc limit ?`,
		string(profileIDs), filter.SearchText, filter.SearchText, sinceMillis, len(filter.Origins), string(origins), filter.OnlyFailed,
		filter.BeforeID, filter.BeforeID, filter.Limit)
	if err != nil {
		return nil, err
	}
	return readHistory(rows)
}

func readHistory(rows *sql.Rows) ([]HistoryEntry, error) {
	defer rows.Close()
	var entries []HistoryEntry
	for rows.Next() {
		var entry HistoryEntry
		var startedAtMillis int64
		if err := rows.Scan(&entry.ID, &entry.ProfileID, &entry.Database, &entry.Statement, &startedAtMillis,
			&entry.DurationMs, &entry.RowsReturned, &entry.RowsAffected, &entry.ErrorMessage, &entry.Origin); err != nil {
			return nil, err
		}
		entry.StartedAt = time.UnixMilli(startedAtMillis)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
