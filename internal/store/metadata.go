package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/gob"
	"time"

	"dbpad/internal/core"
)

// Explorer metadata: the name index (one row per profile and database, the
// entries gob-encoded) and cached listings (one JSON payload per profile,
// database, schema and listing). Nothing here expires; the user refreshes by hand.
const metadataSchema = `
create table if not exists name_index (
	profile_id text not null,
	database_name text not null,
	refreshed_at integer not null,
	entries blob not null,
	primary key (profile_id, database_name)
);
create table if not exists listing_cache (
	profile_id text not null,
	database_name text not null,
	schema_name text not null,
	listing text not null,
	cached_at integer not null,
	payload blob not null,
	primary key (profile_id, database_name, schema_name, listing)
);
`

var _ core.MetadataStore = (*Store)(nil)

// storedEntry is the persisted form of core.IndexEntry (the database is the row key).
type storedEntry struct {
	Kind   string
	Name   string
	Engine string
}

// LoadNameIndex returns every persisted slice of a profile.
func (store *Store) LoadNameIndex(ctx context.Context, profileID string) ([]core.IndexSlice, error) {
	rows, err := store.database.QueryContext(ctx, `select database_name, refreshed_at, entries from name_index where profile_id = ?`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var slices []core.IndexSlice
	for rows.Next() {
		var databaseName string
		var refreshedAtMillis int64
		var encoded []byte
		if err := rows.Scan(&databaseName, &refreshedAtMillis, &encoded); err != nil {
			return nil, err
		}
		var stored []storedEntry
		if err := gob.NewDecoder(bytes.NewReader(encoded)).Decode(&stored); err != nil {
			continue // unreadable slice: treat as missing
		}
		slice := core.IndexSlice{Database: databaseName, RefreshedAt: time.UnixMilli(refreshedAtMillis), Entries: make([]core.IndexEntry, len(stored))}
		for position, entry := range stored {
			slice.Entries[position] = core.IndexEntry{Database: databaseName, Kind: core.ObjectKind(entry.Kind), Name: entry.Name, Engine: entry.Engine}
		}
		slices = append(slices, slice)
	}
	return slices, rows.Err()
}

// SaveNameIndexSlice replaces one database's slice.
func (store *Store) SaveNameIndexSlice(ctx context.Context, profileID string, slice core.IndexSlice) error {
	stored := make([]storedEntry, len(slice.Entries))
	for position, entry := range slice.Entries {
		stored[position] = storedEntry{Kind: string(entry.Kind), Name: entry.Name, Engine: entry.Engine}
	}
	var encoded bytes.Buffer
	if err := gob.NewEncoder(&encoded).Encode(stored); err != nil {
		return err
	}
	_, err := store.database.ExecContext(ctx,
		`insert into name_index (profile_id, database_name, refreshed_at, entries) values (?, ?, ?, ?)
		 on conflict (profile_id, database_name) do update set refreshed_at = excluded.refreshed_at, entries = excluded.entries`,
		profileID, slice.Database, slice.RefreshedAt.UnixMilli(), encoded.Bytes())
	return err
}

// DeleteNameIndex removes every slice of a profile.
func (store *Store) DeleteNameIndex(ctx context.Context, profileID string) error {
	_, err := store.database.ExecContext(ctx, `delete from name_index where profile_id = ?`, profileID)
	return err
}

// LoadListing returns a cached listing payload.
func (store *Store) LoadListing(ctx context.Context, profileID string, database string, schema string, listing string) ([]byte, time.Time, bool, error) {
	var payload []byte
	var cachedAtMillis int64
	err := store.database.QueryRowContext(ctx,
		`select payload, cached_at from listing_cache where profile_id = ? and database_name = ? and schema_name = ? and listing = ?`,
		profileID, database, schema, listing).Scan(&payload, &cachedAtMillis)
	if err == sql.ErrNoRows {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		return nil, time.Time{}, false, err
	}
	return payload, time.UnixMilli(cachedAtMillis), true, nil
}

// SaveListing stores a listing payload.
func (store *Store) SaveListing(ctx context.Context, profileID string, database string, schema string, listing string, payload []byte, cachedAt time.Time) error {
	_, err := store.database.ExecContext(ctx,
		`insert into listing_cache (profile_id, database_name, schema_name, listing, cached_at, payload) values (?, ?, ?, ?, ?, ?)
		 on conflict (profile_id, database_name, schema_name, listing) do update set cached_at = excluded.cached_at, payload = excluded.payload`,
		profileID, database, schema, listing, cachedAt.UnixMilli(), payload)
	return err
}

// DeleteListings removes the listings with exactly this database and schema.
func (store *Store) DeleteListings(ctx context.Context, profileID string, database string, schema string) error {
	_, err := store.database.ExecContext(ctx, `delete from listing_cache where profile_id = ? and database_name = ? and schema_name = ?`, profileID, database, schema)
	return err
}

// DeleteDatabaseListings removes every listing of one database.
func (store *Store) DeleteDatabaseListings(ctx context.Context, profileID string, database string) error {
	_, err := store.database.ExecContext(ctx, `delete from listing_cache where profile_id = ? and database_name = ?`, profileID, database)
	return err
}

// DeleteAllListings removes every cached listing of a profile.
func (store *Store) DeleteAllListings(ctx context.Context, profileID string) error {
	_, err := store.database.ExecContext(ctx, `delete from listing_cache where profile_id = ?`, profileID)
	return err
}
