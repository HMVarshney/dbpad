package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Listing cache. Metadata listings (databases, schemas, objects) are cached in
// the local store and served from there; the server is queried only on a cache
// miss or an explicit refresh. Nothing is refreshed on an interval, ever: the
// user refreshes by hand. Describe and definition are never cached.

// ListingStore persists listing payloads (internal/store implements it).
// database and schema are "" where a listing has none.
type ListingStore interface {
	LoadListing(ctx context.Context, profileID string, database string, schema string, listing string) (payload []byte, cachedAt time.Time, found bool, err error)
	SaveListing(ctx context.Context, profileID string, database string, schema string, listing string, payload []byte, cachedAt time.Time) error
	// DeleteListings removes every variant of the listing with exactly this database and schema.
	DeleteListings(ctx context.Context, profileID string, database string, schema string) error
	// DeleteDatabaseListings removes every listing of a database (schemas and objects).
	DeleteDatabaseListings(ctx context.Context, profileID string, database string) error
	DeleteAllListings(ctx context.Context, profileID string) error
}

// MetadataStore is the local persistence the manager uses for the explorer.
type MetadataStore interface {
	IndexStore
	ListingStore
}

func listingName(base string, includeSystem bool) string {
	if includeSystem {
		return base + "+system"
	}
	return base
}

// cachedListing reads a cached listing into target.
func (manager *Manager) cachedListing(ctx context.Context, profileID string, database string, schema string, listing string, target any) (time.Time, bool) {
	metadataStore := manager.currentMetadataStore()
	if metadataStore == nil {
		return time.Time{}, false
	}
	payload, cachedAt, found, err := metadataStore.LoadListing(ctx, profileID, database, schema, listing)
	if err != nil || !found {
		return time.Time{}, false
	}
	if err := json.Unmarshal(payload, target); err != nil {
		return time.Time{}, false
	}
	return cachedAt, true
}

func (manager *Manager) storeListing(ctx context.Context, profileID string, database string, schema string, listing string, value any, cachedAt time.Time) {
	metadataStore := manager.currentMetadataStore()
	if metadataStore == nil {
		return
	}
	if payload, err := json.Marshal(value); err == nil {
		_ = metadataStore.SaveListing(ctx, profileID, database, schema, listing, payload, cachedAt)
	}
}

// databaseKey is the cache key part for a database: Postgres listings belong
// to one database (the profile's default when empty); ClickHouse schema and
// databases listings are server-wide.
func databaseKey(profile Profile, database string) string {
	if profile.Kind == KindPostgres && database == "" {
		return profile.Database
	}
	return database
}

// Databases returns the cached database list, reading the server on a miss.
func (manager *Manager) Databases(ctx context.Context, profileID string, includeSystem bool) (DatabasesResult, error) {
	listing := listingName("databases", includeSystem)
	var result DatabasesResult
	if cachedAt, hit := manager.cachedListing(ctx, profileID, "", "", listing, &result); hit {
		result.CachedAt = cachedAt
		return result, nil
	}
	schemaSource, err := manager.SchemaSource(ctx, profileID, "")
	if err != nil {
		return DatabasesResult{}, err
	}
	databases, err := schemaSource.ListDatabases(ctx, includeSystem)
	if err != nil {
		return DatabasesResult{}, err
	}
	result = DatabasesResult{Databases: databases, CachedAt: nowMillis()}
	manager.storeListing(ctx, profileID, "", "", listing, result, result.CachedAt)
	return result, nil
}

// Schemas returns the cached schema list of a database, reading the server on a miss.
func (manager *Manager) Schemas(ctx context.Context, profileID string, database string, includeSystem bool) (SchemasResult, error) {
	profile, found := manager.profileByID(profileID)
	if !found {
		return SchemasResult{}, fmt.Errorf("%w: %s", ErrUnknownProfile, profileID)
	}
	key := databaseKey(profile, database)
	if profile.Kind != KindPostgres {
		key = ""
	}
	listing := listingName("schemas", includeSystem)
	var result SchemasResult
	if cachedAt, hit := manager.cachedListing(ctx, profileID, key, "", listing, &result); hit {
		result.CachedAt = cachedAt
		return result, nil
	}
	schemaSource, err := manager.SchemaSource(ctx, profileID, database)
	if err != nil {
		return SchemasResult{}, err
	}
	schemas, err := schemaSource.ListSchemas(ctx, includeSystem)
	if err != nil {
		return SchemasResult{}, err
	}
	result = SchemasResult{Schemas: schemas, CachedAt: nowMillis()}
	manager.storeListing(ctx, profileID, key, "", listing, result, result.CachedAt)
	return result, nil
}

// Objects returns the cached objects of a schema (Postgres) or database
// (ClickHouse), reading the server on a miss. The cache always holds up to
// ListingObjectLimit objects; the request limit (default DefaultObjectLimit) is applied on the way out.
// A live ClickHouse listing also refreshes that database's name-index slice.
func (manager *Manager) Objects(ctx context.Context, profileID string, request ObjectsRequest) (ObjectsResult, error) {
	profile, found := manager.profileByID(profileID)
	if !found {
		return ObjectsResult{}, fmt.Errorf("%w: %s", ErrUnknownProfile, profileID)
	}
	database, schema := databaseKey(profile, request.Database), request.Schema
	if profile.Kind != KindPostgres {
		database, schema = request.Database, ""
		if database == "" {
			database = request.Schema
		}
	}
	listing := listingName("objects", request.IncludeSystem)
	var result ObjectsResult
	if cachedAt, hit := manager.cachedListing(ctx, profileID, database, schema, listing, &result); hit && !(result.Truncated && request.Limit > objectCount(result)) {
		result.CachedAt = cachedAt
		return limitObjects(result, request.Limit), nil
	}
	schemaSource, err := manager.SchemaSource(ctx, profileID, request.Database)
	if err != nil {
		return ObjectsResult{}, err
	}
	liveRequest := request
	liveRequest.Limit = max(request.Limit, ListingObjectLimit)
	result = ObjectsResult{}
	result, err = schemaSource.ListObjects(ctx, liveRequest)
	if err != nil {
		return ObjectsResult{}, err
	}
	result.CachedAt = nowMillis()
	manager.storeListing(ctx, profileID, database, schema, listing, result, result.CachedAt)
	if profile.Kind == KindClickHouse && !result.Truncated && !request.IncludeSystem && len(result.Schemas) > 0 {
		manager.noteListing(profileID, database, result.Schemas[0].Objects)
	}
	return limitObjects(result, request.Limit), nil
}

func objectCount(result ObjectsResult) int {
	count := 0
	for _, node := range result.Schemas {
		if !node.Global {
			count += len(node.Objects)
		}
	}
	return count
}

// limitObjects cuts a result to limit objects (0 = DefaultObjectLimit).
func limitObjects(result ObjectsResult, limit int) ObjectsResult {
	if limit <= 0 {
		limit = DefaultObjectLimit
	}
	remaining := limit
	cut := ObjectsResult{CachedAt: result.CachedAt, Truncated: result.Truncated, Schemas: make([]SchemaNode, 0, len(result.Schemas))}
	for _, node := range result.Schemas {
		if len(node.Objects) > remaining {
			node.Objects = node.Objects[:remaining]
			cut.Truncated = true
		}
		remaining -= len(node.Objects)
		cut.Schemas = append(cut.Schemas, node)
	}
	return cut
}

// RefreshListing re-reads one listing from the server (the user asked for it):
//   - no database, no schema: the database list (ClickHouse: and the schema list);
//   - Postgres database: its schema list, dropping every cached listing of that database;
//   - Postgres database + schema: that schema's objects;
//   - ClickHouse database: its objects and its slice of the name index.
//
// It returns when the listing was read. Callers re-request what they show.
func (manager *Manager) RefreshListing(ctx context.Context, profileID string, database string, schema string, includeSystem bool) (time.Time, error) {
	profile, found := manager.profileByID(profileID)
	if !found {
		return time.Time{}, fmt.Errorf("%w: %s", ErrUnknownProfile, profileID)
	}
	metadataStore := manager.currentMetadataStore()
	drop := func(deleteFrom func(MetadataStore) error) {
		if metadataStore != nil {
			_ = deleteFrom(metadataStore)
		}
	}
	switch {
	case database == "" && schema == "":
		drop(func(store MetadataStore) error { return store.DeleteListings(ctx, profileID, "", "") })
		result, err := manager.Databases(ctx, profileID, includeSystem)
		return result.CachedAt, err
	case profile.Kind == KindPostgres && schema == "":
		key := databaseKey(profile, database)
		drop(func(store MetadataStore) error { return store.DeleteDatabaseListings(ctx, profileID, key) })
		result, err := manager.Schemas(ctx, profileID, database, includeSystem)
		return result.CachedAt, err
	case profile.Kind == KindPostgres:
		key := databaseKey(profile, database)
		drop(func(store MetadataStore) error { return store.DeleteListings(ctx, profileID, key, schema) })
		result, err := manager.Objects(ctx, profileID, ObjectsRequest{Database: database, Schema: schema, IncludeSystem: includeSystem})
		return result.CachedAt, err
	default:
		drop(func(store MetadataStore) error { return store.DeleteDatabaseListings(ctx, profileID, database) })
		result, err := manager.Objects(ctx, profileID, ObjectsRequest{Database: database, IncludeSystem: includeSystem})
		return result.CachedAt, err
	}
}

// nowMillis is the current time at the precision the store keeps, so a value
// read back from the cache equals the one returned when it was stored.
func nowMillis() time.Time { return time.UnixMilli(time.Now().UnixMilli()) }
