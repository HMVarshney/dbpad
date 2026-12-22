package server

import (
	"net/http"
	"strconv"
	"strings"
	"sync"

	"dbpad/internal/core"
)

// foreignKeyCache keeps foreign keys per (profile, database, table OID) in
// memory for the app's life. Nothing expires it: the explorer's refresh of the
// database (or a profile change) clears it.
type foreignKeyCache struct {
	mutex   sync.Mutex
	entries map[string]core.ForeignKeys
}

func foreignKeyCacheKey(profileID string, database string, tableOID uint32) string {
	return profileID + "\x00" + database + "\x00" + strconv.FormatUint(uint64(tableOID), 10)
}

func (cache *foreignKeyCache) get(profileID string, database string, tableOID uint32) (core.ForeignKeys, bool) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	foreignKeys, found := cache.entries[foreignKeyCacheKey(profileID, database, tableOID)]
	return foreignKeys, found
}

func (cache *foreignKeyCache) put(profileID string, database string, tableOID uint32, foreignKeys core.ForeignKeys) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	if cache.entries == nil {
		cache.entries = map[string]core.ForeignKeys{}
	}
	cache.entries[foreignKeyCacheKey(profileID, database, tableOID)] = foreignKeys
}

// forget drops a profile's entries; with a database, only that database's.
func (cache *foreignKeyCache) forget(profileID string, database string) {
	prefix := profileID + "\x00"
	if database != "" {
		prefix += database + "\x00"
	}
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	for key := range cache.entries {
		if strings.HasPrefix(key, prefix) {
			delete(cache.entries, key)
		}
	}
}

// GET /api/profiles/{id}/foreign-keys?database=X&tableOid=N
// Postgres only (422 otherwise): both directions of one table's foreign keys.
func (apiServer *server) handleForeignKeys(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	tableOID, parseErr := strconv.ParseUint(query.Get("tableOid"), 10, 32)
	if parseErr != nil || tableOID == 0 {
		writeError(w, http.StatusBadRequest, "tableOid must be a positive integer")
		return
	}
	profile, schemaSource, ok := apiServer.schemaSourceFor(w, r, query.Get("database"))
	if !ok {
		return
	}
	foreignKeySource, supported := schemaSource.(core.ForeignKeySource)
	if profile.Kind != core.KindPostgres || !supported {
		writeError(w, http.StatusUnprocessableEntity, "foreign keys are only available for Postgres connections")
		return
	}
	database := query.Get("database")
	if cached, found := apiServer.foreignKeys.get(profile.ID, database, uint32(tableOID)); found {
		writeJSON(w, http.StatusOK, cached)
		return
	}
	foreignKeys, err := foreignKeySource.ForeignKeys(r.Context(), uint32(tableOID))
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	apiServer.foreignKeys.put(profile.ID, database, uint32(tableOID), foreignKeys)
	writeJSON(w, http.StatusOK, foreignKeys)
}
