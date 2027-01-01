package server

import (
	"context"
	"net/http"

	"dbpad/internal/settings"
	"dbpad/internal/tools"
)

// SettingsStore reads and writes settings.yaml (internal/settings.Store).
type SettingsStore interface {
	Get() (settings.Settings, error)
	SetPostgresBinDir(directory string) error
	SetAIAccess(profileID string, allowed bool) error
}

// configuredBinDir is the user's binaries folder ("" when unset).
func (apiServer *server) configuredBinDir() string {
	if apiServer.config.Settings == nil {
		return ""
	}
	current, err := apiServer.config.Settings.Get()
	if err != nil {
		return ""
	}
	return current.PostgresBinDir
}

func (apiServer *server) discoverTools(ctx context.Context) tools.Set {
	return tools.Discover(ctx, apiServer.configuredBinDir())
}

// GET /api/tools → { psql?, pgRestore?, pgDump?: { path, version, major }, binDir?, candidates? }
func (apiServer *server) handleTools(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, apiServer.discoverTools(r.Context()))
}

// GET /api/settings → { postgresBinDir }
func (apiServer *server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	if apiServer.config.Settings == nil {
		writeJSON(w, http.StatusOK, settings.Settings{})
		return
	}
	current, err := apiServer.config.Settings.Get()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, current)
}

// PUT /api/settings { postgresBinDir } → the saved settings.
func (apiServer *server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	if apiServer.config.Settings == nil {
		writeError(w, http.StatusNotImplemented, "settings are not available")
		return
	}
	var request settings.Settings
	if !decodeBody(w, r, &request) {
		return
	}
	if err := apiServer.config.Settings.SetPostgresBinDir(request.PostgresBinDir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiServer.handleGetSettings(w, r)
}
