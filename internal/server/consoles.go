package server

import (
	"errors"
	"net/http"
	"time"

	"dbpad/internal/consoles"
)

// consoleResponse is a console's metadata; text is only set by the endpoints that return it.
type consoleResponse struct {
	consoles.Console
	Text *string `json:"text,omitempty"`
}

func (apiServer *server) consoleStore(w http.ResponseWriter) *consoles.Store {
	if apiServer.config.Consoles == nil {
		writeError(w, http.StatusServiceUnavailable, "console storage is not available")
		return nil
	}
	return apiServer.config.Consoles
}

func writeConsoleError(w http.ResponseWriter, err error) {
	var nameError *consoles.NameError
	var conflictError *consoles.ConflictError
	switch {
	case errors.As(err, &conflictError):
		writeJSON(w, http.StatusConflict, map[string]any{
			"message": conflictError.Error(), "code": "modified_on_disk",
			"text": conflictError.Text, "modifiedAt": conflictError.ModifiedAt,
		})
	case errors.As(err, &nameError):
		writeError(w, http.StatusBadRequest, nameError.Message)
	case errors.Is(err, consoles.ErrNameTaken):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, consoles.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "console storage: "+err.Error())
	}
}

func (apiServer *server) handleListConsoles(w http.ResponseWriter, r *http.Request) {
	consoleStore := apiServer.consoleStore(w)
	if consoleStore == nil {
		return
	}
	profileID := r.PathValue("id")
	if _, found := apiServer.config.ProfileByID(profileID); !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+profileID)
		return
	}
	listed, err := consoleStore.List(profileID)
	if err != nil {
		writeConsoleError(w, err)
		return
	}
	responses := make([]consoleResponse, 0, len(listed))
	for _, listedConsole := range listed {
		responses = append(responses, consoleResponse{Console: listedConsole})
	}
	writeJSON(w, http.StatusOK, responses)
}

func (apiServer *server) handleCreateConsole(w http.ResponseWriter, r *http.Request) {
	consoleStore := apiServer.consoleStore(w)
	if consoleStore == nil {
		return
	}
	profileID := r.PathValue("id")
	if _, found := apiServer.config.ProfileByID(profileID); !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+profileID)
		return
	}
	var request struct {
		Database string `json:"database"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	createdConsole, err := consoleStore.Create(profileID, request.Database)
	if err != nil {
		writeConsoleError(w, err)
		return
	}
	emptyText := ""
	writeJSON(w, http.StatusCreated, consoleResponse{Console: createdConsole, Text: &emptyText})
}

func (apiServer *server) handleGetConsole(w http.ResponseWriter, r *http.Request) {
	consoleStore := apiServer.consoleStore(w)
	if consoleStore == nil {
		return
	}
	openedConsole, text, err := consoleStore.Open(r.PathValue("consoleId"))
	if err != nil {
		writeConsoleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, consoleResponse{Console: openedConsole, Text: &text})
}

func (apiServer *server) handleSaveConsole(w http.ResponseWriter, r *http.Request) {
	consoleStore := apiServer.consoleStore(w)
	if consoleStore == nil {
		return
	}
	var request struct {
		Text           *string `json:"text"`
		BaseModifiedAt *string `json:"baseModifiedAt"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	if request.Text == nil {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	var baseModifiedAt *time.Time
	if request.BaseModifiedAt != nil && *request.BaseModifiedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, *request.BaseModifiedAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "baseModifiedAt must be an RFC 3339 time")
			return
		}
		baseModifiedAt = &parsed
	}
	savedConsole, err := consoleStore.Save(r.PathValue("consoleId"), *request.Text, baseModifiedAt)
	if err != nil {
		writeConsoleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, consoleResponse{Console: savedConsole})
}

func (apiServer *server) handleUpdateConsole(w http.ResponseWriter, r *http.Request) {
	consoleStore := apiServer.consoleStore(w)
	if consoleStore == nil {
		return
	}
	var request struct {
		Name     *string `json:"name"`
		Database *string `json:"database"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	updatedConsole, err := consoleStore.Update(r.PathValue("consoleId"), consoles.ConsoleChanges{Name: request.Name, Database: request.Database})
	if err != nil {
		writeConsoleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, consoleResponse{Console: updatedConsole})
}

func (apiServer *server) handleDeleteConsole(w http.ResponseWriter, r *http.Request) {
	consoleStore := apiServer.consoleStore(w)
	if consoleStore == nil {
		return
	}
	if err := consoleStore.Delete(r.PathValue("consoleId")); err != nil {
		writeConsoleError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
