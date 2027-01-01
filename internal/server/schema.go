package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dbpad/internal/core"
)

// SchemaProvider is the part of *core.Manager the explorer endpoints use. The
// returned source runs metadata queries on its own read-only connections,
// never on a tab session.
//
// Listings (databases, schemas, objects) and the ClickHouse name index are
// served from the local cache; the server is read on a cache miss or an
// explicit refresh only. Describe and definition always read live.
type SchemaProvider interface {
	SchemaSource(ctx context.Context, profileID string, database string) (core.SchemaSource, error)
	Databases(ctx context.Context, profileID string, includeSystem bool) (core.DatabasesResult, error)
	Schemas(ctx context.Context, profileID string, database string, includeSystem bool) (core.SchemasResult, error)
	Objects(ctx context.Context, profileID string, request core.ObjectsRequest) (core.ObjectsResult, error)
	RefreshListing(ctx context.Context, profileID string, database string, schema string, includeSystem bool) (time.Time, error)
	// SearchNames returns core.ErrNoNameIndex for sources searched directly (Postgres).
	SearchNames(ctx context.Context, profileID string, request core.SearchRequest) (core.SearchResult, error)
	// RefreshIndex rebuilds only the index slices of the scope's databases.
	RefreshIndex(ctx context.Context, profileID string, scope core.IndexScope) error
	// ForgetProfile closes a profile and deletes its cached index and listings.
	ForgetProfile(profileID string)
}

const (
	maxObjectLimit = core.MaxObjectLimit
	maxSearchLimit = 1000
)

// forgetExplorerCache deletes a profile's cached listings and name index (and
// cancels a running index build). Called when a profile is edited or deleted.
func (apiServer *server) forgetExplorerCache(profileID string) {
	apiServer.foreignKeys.forget(profileID, "")
	if apiServer.config.Schemas != nil {
		apiServer.config.Schemas.ForgetProfile(profileID)
	}
}

// pointsAtDifferentServer reports whether an edit changed what the profile
// connects to (and so what its cached metadata describes).
func pointsAtDifferentServer(before core.Profile, after core.Profile) bool {
	return before.Kind != after.Kind || before.Host != after.Host || before.Port != after.Port ||
		before.Database != after.Database || before.User != after.User || before.TLS != after.TLS || before.Protocol != after.Protocol ||
		before.Region != after.Region || before.AWSProfile != after.AWSProfile || before.Engine != after.Engine
}

func queryFlag(r *http.Request, name string) bool {
	value := r.URL.Query().Get(name)
	return value == "1" || value == "true"
}

// indexScopeFromQuery reads `databases` (comma-separated, and/or repeated) and
// `allDatabases`. Names are trimmed; empty and repeated ones are dropped.
func indexScopeFromQuery(r *http.Request) core.IndexScope {
	scope := core.IndexScope{AllDatabases: queryFlag(r, "allDatabases")}
	seen := map[string]bool{}
	for _, value := range r.URL.Query()["databases"] {
		for _, name := range strings.Split(value, ",") {
			name = strings.TrimSpace(name)
			if name != "" && !seen[name] {
				seen[name] = true
				scope.Databases = append(scope.Databases, name)
			}
		}
	}
	return scope
}

// writeSchemaError maps explorer errors to HTTP statuses.
func writeSchemaError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, core.ErrUnknownProfile), errors.Is(err, core.ErrObjectNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, core.ErrUnsupportedObjectKind):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, core.ErrScopeRequired), errors.Is(err, core.ErrSchemaNotSupported), errors.Is(err, core.ErrIndexScopeRequired):
		writeError(w, http.StatusBadRequest, err.Error())
	case r.Context().Err() != nil:
		// The client gave up (a superseded search); nobody reads this.
		writeError(w, 499, "request cancelled")
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

// schemaSourceFor resolves the profile and its explorer source, writing the
// error response itself when it cannot.
func (apiServer *server) schemaSourceFor(w http.ResponseWriter, r *http.Request, database string) (core.Profile, core.SchemaSource, bool) {
	profile, found := apiServer.config.ProfileByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile")
		return core.Profile{}, nil, false
	}
	if apiServer.config.Schemas == nil {
		writeError(w, http.StatusBadRequest, core.ErrSchemaNotSupported.Error())
		return core.Profile{}, nil, false
	}
	schemaSource, err := apiServer.config.Schemas.SchemaSource(r.Context(), profile.ID, database)
	if err != nil {
		writeSchemaError(w, r, err)
		return core.Profile{}, nil, false
	}
	return profile, schemaSource, true
}

func parseLimit(w http.ResponseWriter, r *http.Request, maximum int) (int, bool) {
	limitText := r.URL.Query().Get("limit")
	if limitText == "" {
		return 0, true
	}
	limit, err := strconv.Atoi(limitText)
	if err != nil || limit < 1 {
		writeError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	return min(limit, maximum), true
}

func validObjectKind(kind core.ObjectKind) bool {
	for _, known := range core.AllObjectKinds {
		if kind == known {
			return true
		}
	}
	return false
}

// GET /api/profiles/{id}/databases
func (apiServer *server) handleDatabases(w http.ResponseWriter, r *http.Request) {
	if !apiServer.requireProvider(w, r) {
		return
	}
	result, err := apiServer.config.Schemas.Databases(r.Context(), r.PathValue("id"), queryFlag(r, "includeSystem"))
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	if result.Databases == nil {
		result.Databases = []core.DatabaseInfo{}
	}
	writeJSON(w, http.StatusOK, result)
}

// GET /api/profiles/{id}/schemas?database=X
func (apiServer *server) handleSchemas(w http.ResponseWriter, r *http.Request) {
	if !apiServer.requireProvider(w, r) {
		return
	}
	result, err := apiServer.config.Schemas.Schemas(r.Context(), r.PathValue("id"), r.URL.Query().Get("database"), queryFlag(r, "includeSystem"))
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	if result.Schemas == nil {
		result.Schemas = []core.SchemaSummary{}
	}
	writeJSON(w, http.StatusOK, result)
}

// requireProvider checks the profile exists and the explorer is wired,
// writing the error response itself when not.
func (apiServer *server) requireProvider(w http.ResponseWriter, r *http.Request) bool {
	if _, found := apiServer.config.ProfileByID(r.PathValue("id")); !found {
		writeError(w, http.StatusNotFound, "unknown profile")
		return false
	}
	if apiServer.config.Schemas == nil {
		writeError(w, http.StatusBadRequest, core.ErrSchemaNotSupported.Error())
		return false
	}
	return true
}

// POST /api/profiles/{id}/refresh?database=X[&schema=S][&includeSystem=1]
// Re-reads one listing from the server (the user's manual refresh).
func (apiServer *server) handleRefreshListing(w http.ResponseWriter, r *http.Request) {
	if !apiServer.requireProvider(w, r) {
		return
	}
	query := r.URL.Query()
	// A refresh of a database/schema also drops that database's cached foreign keys.
	apiServer.foreignKeys.forget(r.PathValue("id"), query.Get("database"))
	cachedAt, err := apiServer.config.Schemas.RefreshListing(r.Context(), r.PathValue("id"), query.Get("database"), query.Get("schema"), queryFlag(r, "includeSystem"))
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cachedAt": cachedAt})
}

// POST /api/profiles/{id}/index/refresh?databases=a,b,c | allDatabases=1
// Rebuilds the ClickHouse name index of the requested databases only, in the
// background (202), and drops their cached listings. 400 for ClickHouse
// without databases/allDatabases. A no-op (202) for Postgres, which has no index.
func (apiServer *server) handleRefreshIndex(w http.ResponseWriter, r *http.Request) {
	if !apiServer.requireProvider(w, r) {
		return
	}
	apiServer.foreignKeys.forget(r.PathValue("id"), "")
	err := apiServer.config.Schemas.RefreshIndex(r.Context(), r.PathValue("id"), indexScopeFromQuery(r))
	if err != nil && !errors.Is(err, core.ErrNoNameIndex) {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": err == nil})
}

// GET /api/profiles/{id}/objects?database=X&schema=S&includeSystem=0|1&limit=N
func (apiServer *server) handleObjects(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	profile, found := apiServer.config.ProfileByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile")
		return
	}
	switch {
	case profile.Kind == core.KindPostgres && query.Get("schema") == "":
		writeError(w, http.StatusBadRequest, "schema is required")
		return
	case profile.Kind != core.KindPostgres && query.Get("database") == "":
		writeError(w, http.StatusBadRequest, "database is required")
		return
	}
	limit, ok := parseLimit(w, r, maxObjectLimit)
	if !ok {
		return
	}
	if !apiServer.requireProvider(w, r) {
		return
	}
	result, err := apiServer.config.Schemas.Objects(r.Context(), r.PathValue("id"), core.ObjectsRequest{
		Database: query.Get("database"), Schema: query.Get("schema"), IncludeSystem: queryFlag(r, "includeSystem"), Limit: limit,
	})
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	if result.Schemas == nil {
		result.Schemas = []core.SchemaNode{}
	}
	writeJSON(w, http.StatusOK, result)
}

// GET /api/profiles/{id}/search?q=&database=&databases=a,b|allDatabases=1&kinds=a,b&limit=N&includeSystem=
// ClickHouse needs databases or allDatabases (400 otherwise); Postgres uses database.
func (apiServer *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	searchText := strings.TrimSpace(query.Get("q"))
	if searchText == "" {
		writeError(w, http.StatusBadRequest, "q is required")
		return
	}
	var kinds []core.ObjectKind
	if kindsText := query.Get("kinds"); kindsText != "" {
		for _, kindText := range strings.Split(kindsText, ",") {
			kind := core.ObjectKind(strings.TrimSpace(kindText))
			if !validObjectKind(kind) {
				writeError(w, http.StatusBadRequest, "unknown kind "+strconv.Quote(string(kind)))
				return
			}
			kinds = append(kinds, kind)
		}
	}
	limit, ok := parseLimit(w, r, maxSearchLimit)
	if !ok {
		return
	}
	if !apiServer.requireProvider(w, r) {
		return
	}
	searchRequest := core.SearchRequest{
		Database: query.Get("database"), Scope: indexScopeFromQuery(r), Query: searchText, Kinds: kinds,
		IncludeSystem: queryFlag(r, "includeSystem"), SavedOnly: queryFlag(r, "savedOnly"), Limit: limit,
	}
	// ClickHouse is searched in the name index (memory); Postgres reads its catalog directly.
	result, err := apiServer.config.Schemas.SearchNames(r.Context(), r.PathValue("id"), searchRequest)
	if errors.Is(err, core.ErrNoNameIndex) {
		var schemaSource core.SchemaSource
		_, schemaSource, ok = apiServer.schemaSourceFor(w, r, query.Get("database"))
		if !ok {
			return
		}
		result, err = schemaSource.Search(r.Context(), searchRequest)
	}
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	if result.Results == nil {
		result.Results = []core.SearchHit{}
	}
	writeJSON(w, http.StatusOK, result)
}

// objectRefFromQuery reads database, schema, name, kind and arguments.
func (apiServer *server) objectRefFromQuery(w http.ResponseWriter, r *http.Request) (core.ObjectRef, bool) {
	query := r.URL.Query()
	ref := core.ObjectRef{
		Database: query.Get("database"), Schema: query.Get("schema"), Name: query.Get("name"),
		Kind: core.ObjectKind(query.Get("kind")), Arguments: query.Get("arguments"),
	}
	if !validObjectKind(ref.Kind) {
		writeError(w, http.StatusBadRequest, "kind must be one of the object kinds")
		return ref, false
	}
	if ref.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return ref, false
	}
	return ref, true
}

// GET /api/profiles/{id}/object?database=&schema=&name=&kind=[&arguments=]
func (apiServer *server) handleObject(w http.ResponseWriter, r *http.Request) {
	ref, ok := apiServer.objectRefFromQuery(w, r)
	if !ok {
		return
	}
	_, schemaSource, ok := apiServer.schemaSourceFor(w, r, ref.Database)
	if !ok {
		return
	}
	description, err := schemaSource.DescribeObject(r.Context(), ref)
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, description)
}

// GET /api/profiles/{id}/definition?…same as object…
func (apiServer *server) handleDefinition(w http.ResponseWriter, r *http.Request) {
	ref, ok := apiServer.objectRefFromQuery(w, r)
	if !ok {
		return
	}
	_, schemaSource, ok := apiServer.schemaSourceFor(w, r, ref.Database)
	if !ok {
		return
	}
	definition, err := schemaSource.ObjectDefinition(r.Context(), ref)
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, definition)
}
