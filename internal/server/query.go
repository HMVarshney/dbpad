package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

type runRequest struct {
	SessionID string            `json:"sessionId"`
	QueryID   string            `json:"queryId"`
	ProfileID string            `json:"profileId"`
	Database  string            `json:"database"`
	SQL       string            `json:"sql"`
	RowCap    int               `json:"rowCap"`
	Params    map[string]string `json:"params"`
}

type summaryJSON struct {
	HasResultSet  bool  `json:"hasResultSet"`
	RowsReturned  int   `json:"rowsReturned"`
	RowsAffected  int64 `json:"rowsAffected"`
	Truncated     bool  `json:"truncated"`
	DurationMs    int64 `json:"durationMs"`
	InTransaction bool  `json:"inTransaction"`
}

func toSummaryJSON(summary core.QuerySummary) summaryJSON {
	return summaryJSON{
		HasResultSet: summary.HasResultSet, RowsReturned: summary.RowsReturned, RowsAffected: summary.RowsAffected,
		Truncated: summary.Truncated, DurationMs: summary.Duration.Milliseconds(),
		InTransaction: summary.InTransaction,
	}
}

// ndjsonSink writes result batches as flushed NDJSON lines. The response
// header is written lazily, so an error before any output can still be a
// plain HTTP error.
type ndjsonSink struct {
	responseWriter http.ResponseWriter
	flusher        http.Flusher
	encoder        *json.Encoder
	started        bool
}

func newNDJSONSink(responseWriter http.ResponseWriter, flusher http.Flusher) *ndjsonSink {
	encoder := json.NewEncoder(responseWriter)
	encoder.SetEscapeHTML(false)
	return &ndjsonSink{responseWriter: responseWriter, flusher: flusher, encoder: encoder}
}

func (sink *ndjsonSink) writeLine(line any) error {
	if !sink.started {
		sink.responseWriter.Header().Set("Content-Type", "application/x-ndjson")
		sink.responseWriter.WriteHeader(http.StatusOK)
		sink.started = true
	}
	if err := sink.encoder.Encode(line); err != nil {
		return err
	}
	sink.flusher.Flush()
	return nil
}

func (sink *ndjsonSink) Columns(columns []core.Column) error {
	return sink.writeLine(map[string]any{"type": "columns", "columns": columns})
}

func (sink *ndjsonSink) Rows(rowBatch [][]any) error {
	return sink.writeLine(map[string]any{"type": "rows", "rows": rowBatch})
}

func (apiServer *server) handleQuery(w http.ResponseWriter, r *http.Request) {
	var request runRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if request.SessionID == "" || request.QueryID == "" || request.ProfileID == "" || request.SQL == "" {
		writeError(w, http.StatusBadRequest, "sessionId, queryId, profileId and sql are required")
		return
	}
	profile, found := apiServer.config.ProfileByID(request.ProfileID)
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+request.ProfileID)
		return
	}
	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	var boundParams map[string]any
	if len(request.Params) > 0 {
		boundParams = make(map[string]any, len(request.Params))
		for paramName, paramValue := range request.Params {
			boundParams[paramName] = paramValue
		}
	}

	sink := newNDJSONSink(w, flusher)
	startedAt := time.Now()
	summary, runError := apiServer.config.Runner.Run(r.Context(), request.SessionID, request.ProfileID, request.Database,
		core.QueryRequest{QueryID: request.QueryID, SQL: request.SQL, RowCap: request.RowCap, Params: boundParams}, sink)
	if summary.Duration == 0 {
		summary.Duration = time.Since(startedAt)
	}

	if errors.Is(runError, core.ErrSessionBusy) && !sink.started {
		writeError(w, http.StatusConflict, runError.Error())
		return
	}
	database := request.Database
	if database == "" {
		database = profile.Database
	}
	apiServer.recordHistory(r.Context(), request, database, startedAt, summary, runError)

	if runError != nil {
		_ = sink.writeLine(map[string]any{
			"type":            "error",
			"message":         runError.Error(),
			"cancelled":       errors.Is(runError, core.ErrCancelled),
			"sessionReset":    errors.Is(runError, core.ErrSessionLost),
			"readOnlyBlocked": errors.Is(runError, core.ErrReadOnlyOverride),
			"inTransaction":   summary.InTransaction,
		})
		return
	}
	_ = sink.writeLine(map[string]any{"type": "done", "summary": toSummaryJSON(summary)})
}

// recordHistory stores the run (statement text only, never parameter values).
func (apiServer *server) recordHistory(requestContext context.Context, request runRequest, database string, startedAt time.Time, summary core.QuerySummary, runError error) {
	entry := store.HistoryEntry{
		ProfileID: request.ProfileID, Database: database, Statement: request.SQL, StartedAt: startedAt,
		DurationMs: summary.Duration.Milliseconds(), RowsReturned: summary.RowsReturned, RowsAffected: summary.RowsAffected,
	}
	if runError != nil {
		entry.ErrorMessage = runError.Error()
	}
	// The client may already be gone; the run still belongs in history.
	_, _ = apiServer.config.History.AddHistory(context.WithoutCancel(requestContext), entry)
}

func (apiServer *server) handleCancel(w http.ResponseWriter, r *http.Request) {
	var cancelRequest struct {
		QueryID string `json:"queryId"`
	}
	if !decodeBody(w, r, &cancelRequest) {
		return
	}
	if cancelRequest.QueryID == "" {
		writeError(w, http.StatusBadRequest, "queryId is required")
		return
	}
	if err := apiServer.config.Runner.Cancel(r.Context(), cancelRequest.QueryID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (apiServer *server) handleSessionClose(w http.ResponseWriter, r *http.Request) {
	var closeRequest struct {
		SessionID string `json:"sessionId"`
	}
	if !decodeBody(w, r, &closeRequest) {
		return
	}
	if closeRequest.SessionID == "" {
		writeError(w, http.StatusBadRequest, "sessionId is required")
		return
	}
	apiServer.config.Runner.CloseSession(closeRequest.SessionID)
	w.WriteHeader(http.StatusNoContent)
}

func (apiServer *server) handleHistory(w http.ResponseWriter, r *http.Request) {
	queryValues := r.URL.Query()
	limit := 0
	if limitText := queryValues.Get("limit"); limitText != "" {
		parsedLimit, err := strconv.Atoi(limitText)
		if err != nil {
			writeError(w, http.StatusBadRequest, "limit must be a number")
			return
		}
		limit = parsedLimit
	}
	entries, err := apiServer.config.History.SearchHistory(r.Context(), queryValues.Get("profileId"), queryValues.Get("q"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []store.HistoryEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
