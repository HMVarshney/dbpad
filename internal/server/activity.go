package server

import (
	"encoding/json"
	"net/http"

	"dbpad/internal/core"
)

// GET /api/profiles/{id}/activity
// The other sessions' running statements on the server (Postgres: pg_stat_activity, ClickHouse: system.processes),
// longest first. Read-only; always live (never cached). 422 for kinds without it (Redis).
func (apiServer *server) handleActivity(w http.ResponseWriter, r *http.Request) {
	activitySource, ok := apiServer.activitySourceFor(w, r)
	if !ok {
		return
	}
	entries, err := activitySource.Activity(r.Context())
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// POST /api/profiles/{id}/activity/cancel  {"id": "<pid or query id>"}
// Stops one running statement (pg_cancel_backend / KILL QUERY). It never terminates a session and never changes
// data, so it is allowed on read-only and prod profiles; the UI asks for confirmation first.
func (apiServer *server) handleActivityCancel(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&request); err != nil || request.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	activitySource, ok := apiServer.activitySourceFor(w, r)
	if !ok {
		return
	}
	if err := activitySource.CancelActivity(r.Context(), request.ID); err != nil {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (apiServer *server) activitySourceFor(w http.ResponseWriter, r *http.Request) (core.ActivitySource, bool) {
	_, schemaSource, ok := apiServer.schemaSourceFor(w, r, "")
	if !ok {
		return nil, false
	}
	activitySource, supported := schemaSource.(core.ActivitySource)
	if !supported {
		writeError(w, http.StatusUnprocessableEntity, "running queries are not available for this connection kind")
		return nil, false
	}
	return activitySource, true
}
