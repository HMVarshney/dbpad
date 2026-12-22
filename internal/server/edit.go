package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

// editRequest is the body of /api/edit/describe, /preview and /apply. Columns
// come from the query's columns event; the server recomputes the edit target
// from them and uses the client's target only to detect a changed table.
type editRequest struct {
	SessionID string           `json:"sessionId"`
	ProfileID string           `json:"profileId"`
	Database  string           `json:"database"`
	Columns   []core.Column    `json:"columns"`
	Target    core.EditTarget  `json:"target"`
	Changes   []core.RowChange `json:"changes"`
}

// decodeEditBody decodes with UseNumber so large integers and decimals reach
// the database digit for digit.
func decodeEditBody(w http.ResponseWriter, r *http.Request) (editRequest, bool) {
	var request editRequest
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return request, false
	}
	if request.SessionID == "" || request.ProfileID == "" {
		writeError(w, http.StatusBadRequest, "sessionId and profileId are required")
		return request, false
	}
	return request, true
}

// writeEditError maps edit errors to HTTP statuses.
func writeEditError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrSessionBusy), errors.Is(err, core.ErrTableChanged):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, core.ErrReadOnlyProfile):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, core.ErrEditInvalid), errors.Is(err, core.ErrUnknownProfile):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, core.ErrEditFailed):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// withEditableSession runs use on the tab's session. It answers the request
// itself (and returns false) for unknown profiles, non-Postgres and read-only
// profiles, and sessions without editing support.
func (apiServer *server) withEditableSession(w http.ResponseWriter, r *http.Request, request editRequest, describeOnly bool, use func(core.EditableSession) error) (handled bool) {
	profile, found := apiServer.config.ProfileByID(request.ProfileID)
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+request.ProfileID)
		return false
	}
	if profile.Kind != core.KindPostgres {
		if describeOnly {
			writeJSON(w, http.StatusOK, core.EditTarget{Reason: "editing is supported for Postgres only"})
		} else {
			writeError(w, http.StatusBadRequest, "editing is supported for Postgres only")
		}
		return false
	}
	if profile.ReadOnly {
		if describeOnly {
			writeJSON(w, http.StatusOK, core.EditTarget{Reason: "read-only profile"})
		} else {
			writeEditError(w, core.ErrReadOnlyProfile)
		}
		return false
	}
	err := apiServer.config.Runner.WithSession(r.Context(), request.SessionID, request.ProfileID, request.Database, func(session core.SQLSession) error {
		editable, supportsEditing := session.(core.EditableSession)
		if !supportsEditing {
			return errors.New("this session does not support editing")
		}
		return use(editable)
	})
	if err != nil {
		writeEditError(w, err)
		return false
	}
	return true
}

func (apiServer *server) handleEditDescribe(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeEditBody(w, r)
	if !ok {
		return
	}
	var target core.EditTarget
	if apiServer.withEditableSession(w, r, request, true, func(session core.EditableSession) error {
		var err error
		target, err = session.DescribeEditable(r.Context(), request.Columns)
		return err
	}) {
		writeJSON(w, http.StatusOK, target)
	}
}

// freshTarget recomputes the target from the columns and checks it is the
// table the client saw.
func freshTarget(ctx context.Context, session core.EditableSession, request editRequest) (core.EditTarget, error) {
	target, err := session.DescribeEditable(ctx, request.Columns)
	if err != nil {
		return target, err
	}
	if !target.Editable {
		return target, fmt.Errorf("%w: result is not editable: %s", core.ErrEditInvalid, target.Reason)
	}
	if request.Target.TableOID != 0 && request.Target.TableOID != target.TableOID {
		return target, core.ErrTableChanged
	}
	return target, nil
}

func (apiServer *server) handleEditPreview(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeEditBody(w, r)
	if !ok {
		return
	}
	var statements []string
	if apiServer.withEditableSession(w, r, request, false, func(session core.EditableSession) error {
		target, err := freshTarget(r.Context(), session, request)
		if err != nil {
			return err
		}
		statements, err = session.PreviewEdits(r.Context(), target, request.Changes)
		return err
	}) {
		writeJSON(w, http.StatusOK, map[string]any{"statements": statements})
	}
}

func (apiServer *server) handleEditApply(w http.ResponseWriter, r *http.Request) {
	request, ok := decodeEditBody(w, r)
	if !ok {
		return
	}
	profile, _ := apiServer.config.ProfileByID(request.ProfileID)
	var result core.EditResult
	var statements []string
	startedAt := time.Now()
	var applyErr error
	handled := apiServer.withEditableSession(w, r, request, false, func(session core.EditableSession) error {
		target, err := freshTarget(r.Context(), session, request)
		if err != nil {
			return err
		}
		statements, err = session.PreviewEdits(r.Context(), target, request.Changes)
		if err != nil {
			return err
		}
		result, err = session.ApplyEdits(r.Context(), target, request.Changes)
		applyErr = err
		return err
	})
	if len(statements) > 0 && (applyErr == nil || errors.Is(applyErr, core.ErrEditFailed)) {
		database := request.Database
		if database == "" {
			database = profile.Database
		}
		entry := store.HistoryEntry{ProfileID: request.ProfileID, Database: database, Statement: strings.Join(statements, ";\n"),
			StartedAt: startedAt, DurationMs: time.Since(startedAt).Milliseconds(), RowsAffected: int64(result.Applied)}
		if applyErr != nil {
			entry.ErrorMessage = applyErr.Error()
		}
		_, _ = apiServer.config.History.AddHistory(context.WithoutCancel(r.Context()), entry)
	}
	if handled {
		writeJSON(w, http.StatusOK, result)
	}
}
