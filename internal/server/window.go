package server

import "net/http"

// WindowTheme is the look of the page, which the native window has to match.
type WindowTheme string

const (
	WindowThemeLight WindowTheme = "light"
	WindowThemeDark  WindowTheme = "dark"
)

// ThemeMode is what the user chose: a fixed theme or the system's.
type ThemeMode string

const (
	ThemeModeSystem ThemeMode = "system"
	ThemeModeLight  ThemeMode = "light"
	ThemeModeDark   ThemeMode = "dark"
)

func (apiServer *server) handleWindowTheme(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Theme WindowTheme `json:"theme"`
		Mode  ThemeMode   `json:"mode"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	if request.Theme != WindowThemeLight && request.Theme != WindowThemeDark {
		writeError(w, http.StatusBadRequest, "theme must be light or dark")
		return
	}
	if request.Mode != ThemeModeSystem && request.Mode != ThemeModeLight && request.Mode != ThemeModeDark {
		writeError(w, http.StatusBadRequest, "mode must be system, light or dark")
		return
	}
	if apiServer.config.SetWindowTheme != nil {
		apiServer.config.SetWindowTheme(request.Theme, request.Mode)
	}
	w.WriteHeader(http.StatusNoContent)
}
