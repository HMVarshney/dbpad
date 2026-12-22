package server

import "net/http"

// DialogFilter restricts a file dialog: Pattern is a semicolon separated glob
// list such as "*.sql;*.dump".
type DialogFilter struct {
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
}

// OpenDialogOptions configures the native open dialog.
type OpenDialogOptions struct {
	Title   string
	Filters []DialogFilter
	// Directory picks a folder (directory-format dumps) instead of a file.
	Directory bool
}

// SaveDialogOptions configures the native save dialog.
type SaveDialogOptions struct {
	Title       string
	DefaultName string
	Filters     []DialogFilter
}

// FileDialogs are the native file dialogs. main.go implements them with
// Wails; the server never imports Wails, and tests pass a fake. An empty
// path means the user cancelled. Files never pass through the web view: Go
// reads and writes the chosen path itself.
type FileDialogs interface {
	OpenFile(options OpenDialogOptions) (string, error)
	SaveFile(options SaveDialogOptions) (string, error)
}

type dialogRequest struct {
	Title       string         `json:"title"`
	Filters     []DialogFilter `json:"filters"`
	Directory   bool           `json:"directory"`
	DefaultName string         `json:"defaultName"`
}

// pathOrNull is the dialog answer: the chosen path, or null on cancel.
func pathOrNull(path string) map[string]any {
	if path == "" {
		return map[string]any{"path": nil}
	}
	return map[string]any{"path": path}
}

// POST /api/dialog/open { title, filters, directory } → { path | null }
func (apiServer *server) handleDialogOpen(w http.ResponseWriter, r *http.Request) {
	var request dialogRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if apiServer.config.Dialogs == nil {
		writeError(w, http.StatusNotImplemented, "native file dialogs are not available")
		return
	}
	path, err := apiServer.config.Dialogs.OpenFile(OpenDialogOptions{Title: request.Title, Filters: request.Filters, Directory: request.Directory})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pathOrNull(path))
}

// POST /api/dialog/save { title, defaultName, filters } → { path | null }
func (apiServer *server) handleDialogSave(w http.ResponseWriter, r *http.Request) {
	var request dialogRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if apiServer.config.Dialogs == nil {
		writeError(w, http.StatusNotImplemented, "native file dialogs are not available")
		return
	}
	path, err := apiServer.config.Dialogs.SaveFile(SaveDialogOptions{Title: request.Title, DefaultName: request.DefaultName, Filters: request.Filters})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pathOrNull(path))
}
