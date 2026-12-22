package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

// KeyValueProvider is the part of *core.Manager the Redis endpoints use: one source per profile and
// database index, no sessions.
type KeyValueProvider interface {
	KeyValueSource(ctx context.Context, profileID string, database string) (core.KeyValueSource, error)
}

// databaseField is the `db` body field: a database index sent as a number or as text.
type databaseField string

func (field *databaseField) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if bytes.Equal(raw, []byte("null")) {
		return nil
	}
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		*field = databaseField(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return fmt.Errorf("db must be a database index")
	}
	*field = databaseField(number.String())
	return nil
}

// keyValueSourceFor resolves the profile and its Redis source for database databaseText, writing the error
// response itself when it cannot. The returned database text is the normalized index ("0" for "").
func (apiServer *server) keyValueSourceFor(w http.ResponseWriter, r *http.Request, databaseText string) (core.Profile, core.KeyValueSource, string, bool) {
	profile, found := apiServer.config.ProfileByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile")
		return core.Profile{}, nil, "", false
	}
	if profile.Kind != core.KindRedis || apiServer.config.KeyValues == nil {
		writeError(w, http.StatusUnprocessableEntity, core.ErrKeyValueNotSupported.Error())
		return core.Profile{}, nil, "", false
	}
	databaseText = strings.TrimSpace(databaseText)
	if databaseText == "" {
		databaseText = profile.Database
	}
	if databaseText == "" {
		databaseText = "0"
	}
	if databaseIndex, err := strconv.Atoi(databaseText); err != nil || databaseIndex < 0 {
		writeError(w, http.StatusBadRequest, "db must be a non-negative database index")
		return core.Profile{}, nil, "", false
	}
	keyValueSource, err := apiServer.config.KeyValues.KeyValueSource(r.Context(), profile.ID, databaseText)
	if err != nil {
		writeKeyValueError(w, r, err, http.StatusBadGateway)
		return core.Profile{}, nil, "", false
	}
	return profile, keyValueSource, databaseText, true
}

// writeKeyValueError maps Redis module errors to HTTP statuses; other errors (Redis' own error replies,
// transport failures) get fallbackStatus.
func writeKeyValueError(w http.ResponseWriter, r *http.Request, err error, fallbackStatus int) {
	switch {
	case errors.Is(err, core.ErrUnknownProfile), errors.Is(err, core.ErrKeyNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, core.ErrKeyTypeMismatch):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, core.ErrInvalidKeyValueRequest):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, core.ErrKeyValueNotSupported):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case r.Context().Err() != nil:
		writeError(w, 499, "request cancelled")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "the server did not answer within 15 seconds")
	default:
		writeError(w, fallbackStatus, err.Error())
	}
}

func optionalCount(w http.ResponseWriter, countText string) (int, bool) {
	if countText == "" {
		return 0, true
	}
	count, err := strconv.Atoi(countText)
	if err != nil || count < 1 {
		writeError(w, http.StatusBadRequest, "count must be a positive integer")
		return 0, false
	}
	return count, true
}

// GET /api/profiles/{id}/redis/databases
func (apiServer *server) handleRedisDatabases(w http.ResponseWriter, r *http.Request) {
	_, keyValueSource, _, ok := apiServer.keyValueSourceFor(w, r, r.URL.Query().Get("db"))
	if !ok {
		return
	}
	databases, err := keyValueSource.Databases(r.Context())
	if err != nil {
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, http.StatusOK, databases)
}

// GET /api/profiles/{id}/redis/keys?db=&match=&cursor=&count=
func (apiServer *server) handleRedisKeys(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	count, countOK := optionalCount(w, query.Get("count"))
	if !countOK {
		return
	}
	_, keyValueSource, _, ok := apiServer.keyValueSourceFor(w, r, query.Get("db"))
	if !ok {
		return
	}
	keyPage, err := keyValueSource.ScanKeys(r.Context(), core.KeyScanRequest{Match: query.Get("match"), Cursor: query.Get("cursor"), Count: count})
	if err != nil {
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, http.StatusOK, keyPage)
}

// GET /api/profiles/{id}/redis/key?db=&key=
func (apiServer *server) handleRedisKey(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if !query.Has("key") {
		writeError(w, http.StatusBadRequest, "key is required")
		return
	}
	_, keyValueSource, _, ok := apiServer.keyValueSourceFor(w, r, query.Get("db"))
	if !ok {
		return
	}
	keyDetail, err := keyValueSource.KeyDetail(r.Context(), query.Get("key"))
	if err != nil {
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, http.StatusOK, keyDetail)
}

// POST /api/profiles/{id}/redis/value
func (apiServer *server) handleRedisValue(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Database databaseField `json:"db"`
		Key      string        `json:"key"`
		Cursor   string        `json:"cursor"`
		Count    int           `json:"count"`
		Match    string        `json:"match"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	_, keyValueSource, _, ok := apiServer.keyValueSourceFor(w, r, string(request.Database))
	if !ok {
		return
	}
	valuePage, err := keyValueSource.ValuePage(r.Context(), core.ValuePageRequest{Key: request.Key, Cursor: request.Cursor, Count: request.Count, Match: request.Match})
	if err != nil {
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, http.StatusOK, valuePage)
}

type redisEditRequest struct {
	Database   databaseField  `json:"db"`
	Key        string         `json:"key"`
	KeyType    string         `json:"keyType"`
	Edits      []core.KeyEdit `json:"edits"`
	ConfirmKey string         `json:"confirmKey"`
}

// POST /api/profiles/{id}/redis/edit/preview
func (apiServer *server) handleRedisEditPreview(w http.ResponseWriter, r *http.Request) {
	var request redisEditRequest
	if !decodeBody(w, r, &request) {
		return
	}
	_, keyValueSource, _, ok := apiServer.keyValueSourceFor(w, r, string(request.Database))
	if !ok {
		return
	}
	commands, err := keyValueSource.PreviewEdits(request.Key, request.KeyType, request.Edits)
	if err != nil {
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": commands})
}

// POST /api/profiles/{id}/redis/edit/apply: 403 on a read-only profile, 428 on a prod profile unless
// confirmKey equals the key, 409 when the key's type is not keyType.
func (apiServer *server) handleRedisEditApply(w http.ResponseWriter, r *http.Request) {
	var request redisEditRequest
	if !decodeBody(w, r, &request) {
		return
	}
	profile, keyValueSource, database, ok := apiServer.keyValueSourceFor(w, r, string(request.Database))
	if !ok {
		return
	}
	if profile.ReadOnly {
		writeError(w, http.StatusForbidden, "this connection is read-only: edits are not allowed")
		return
	}
	if profile.Prod && request.ConfirmKey != request.Key {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"message":              fmt.Sprintf("This is a prod connection: type the key name %q to confirm the edit.", request.Key),
			"confirmationRequired": true,
		})
		return
	}
	startedAt := time.Now()
	commands, err := keyValueSource.ApplyEdits(r.Context(), request.Key, request.KeyType, request.Edits)
	if err != nil {
		if !errors.Is(err, core.ErrKeyTypeMismatch) && !errors.Is(err, core.ErrInvalidKeyValueRequest) {
			// the transaction ran (or tried to) and failed: it belongs in the history
			if attemptedCommands, previewErr := keyValueSource.PreviewEdits(request.Key, request.KeyType, request.Edits); previewErr == nil {
				apiServer.recordKeyValueHistory(r, profile.ID, database, strings.Join(attemptedCommands, "\n"), startedAt, 0, err.Error())
			}
		}
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	apiServer.recordKeyValueHistory(r, profile.ID, database, strings.Join(commands, "\n"), startedAt, int64(len(commands)), "")
	writeJSON(w, http.StatusOK, map[string]any{"commands": commands})
}

// POST /api/profiles/{id}/redis/command
func (apiServer *server) handleRedisCommand(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Database databaseField `json:"db"`
		Command  string        `json:"command"`
		Confirm  string        `json:"confirm"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	profile, keyValueSource, database, ok := apiServer.keyValueSourceFor(w, r, string(request.Database))
	if !ok {
		return
	}
	startedAt := time.Now()
	result, err := keyValueSource.Execute(r.Context(), request.Command, request.Confirm)
	var refusal *core.CommandRefusal
	if errors.As(err, &refusal) {
		switch refusal.Reason {
		case core.RefusalReadOnly:
			writeError(w, http.StatusForbidden, refusal.Message)
		case core.RefusalConfirmationRequired:
			writeJSON(w, http.StatusPreconditionRequired, map[string]any{"message": refusal.Message, "confirmationRequired": true})
		default:
			writeError(w, http.StatusBadRequest, refusal.Message)
		}
		return
	}
	if err != nil {
		apiServer.recordKeyValueHistory(r, profile.ID, database, result.HistoryStatement, startedAt, 0, err.Error())
		writeKeyValueError(w, r, err, http.StatusUnprocessableEntity)
		return
	}
	replyErrorText := ""
	if replyError, isError := result.Reply.(core.ReplyError); isError {
		replyErrorText = replyError.Error
	}
	apiServer.recordKeyValueHistory(r, profile.ID, database, result.HistoryStatement, startedAt, 0, replyErrorText)
	writeJSON(w, http.StatusOK, map[string]any{"reply": result.Reply, "durationMs": result.Duration.Milliseconds()})
}

// recordKeyValueHistory stores an edit or a console command like a query run (the statement text only).
func (apiServer *server) recordKeyValueHistory(r *http.Request, profileID string, database string, statement string, startedAt time.Time, affected int64, errorMessage string) {
	if apiServer.config.History == nil || statement == "" {
		return
	}
	entry := store.HistoryEntry{
		ProfileID: profileID, Database: database, Statement: statement, StartedAt: startedAt,
		DurationMs: time.Since(startedAt).Milliseconds(), RowsAffected: affected, ErrorMessage: errorMessage,
	}
	// The client may already be gone; the run still belongs in history.
	_, _ = apiServer.config.History.AddHistory(context.WithoutCancel(r.Context()), entry)
}
