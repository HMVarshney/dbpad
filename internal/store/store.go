// Package store keeps dbpad's local state in SQLite: query history (and,
// later, tabs and snippets). It never stores secrets or parameter values.
package store

import (
	"context"
	"database/sql"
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
}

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
	database, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(schema); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("migrate store: %w", err)
	}
	if _, err := database.Exec(metadataSchema); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("migrate store (explorer metadata): %w", err)
	}
	return &Store{database: database}, nil
}

// Close closes the store.
func (store *Store) Close() error { return store.database.Close() }

// AddHistory records a run and returns its ID.
func (store *Store) AddHistory(ctx context.Context, entry HistoryEntry) (int64, error) {
	result, err := store.database.ExecContext(ctx,
		`insert into history (profile_id, database_name, statement, started_at, duration_ms, rows_returned, rows_affected, error_message)
		 values (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ProfileID, entry.Database, entry.Statement, entry.StartedAt.UnixMilli(), entry.DurationMs,
		entry.RowsReturned, entry.RowsAffected, entry.ErrorMessage)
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
		`select id, profile_id, database_name, statement, started_at, duration_ms, rows_returned, rows_affected, error_message
		 from history
		 where (? = '' or profile_id = ?) and (? = '' or instr(lower(statement), lower(?)) > 0)
		 order by started_at desc, id desc limit ?`,
		profileID, profileID, searchText, searchText, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []HistoryEntry
	for rows.Next() {
		var entry HistoryEntry
		var startedAtMillis int64
		if err := rows.Scan(&entry.ID, &entry.ProfileID, &entry.Database, &entry.Statement, &startedAtMillis,
			&entry.DurationMs, &entry.RowsReturned, &entry.RowsAffected, &entry.ErrorMessage); err != nil {
			return nil, err
		}
		entry.StartedAt = time.UnixMilli(startedAtMillis)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
