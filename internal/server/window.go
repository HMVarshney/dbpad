package server

import "net/http"

// WindowTheme is the look of the page, which the native window has to match.
type WindowTheme string

const (
	WindowThemeLight WindowTheme = "light"
	WindowThemeDark  WindowTheme = "dark"
)

func (apiServer *server) handleWindowTheme(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Theme WindowTheme `json:"theme"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	if request.Theme != WindowThemeLight && request.Theme != WindowThemeDark {
		writeError(w, http.StatusBadRequest, "theme must be light or dark")
		return
	}
	if apiServer.config.SetWindowTheme != nil {
		apiServer.config.SetWindowTheme(request.Theme)
	}
	w.WriteHeader(http.StatusNoContent)
}
