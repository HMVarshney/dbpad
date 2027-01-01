package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"dbpad/internal/core"
	"dbpad/internal/settings"
)

const errProdNeedsReadOnlyUser = "AI access to a production connection needs a read-only user"

// currentSettings returns the settings; unreadable ones count as defaults (AI access off).
func (apiServer *server) currentSettings() settings.Settings {
	if apiServer.config.Settings == nil {
		return settings.Settings{}
	}
	current, err := apiServer.config.Settings.Get()
	if err != nil {
		return settings.Settings{}
	}
	return current
}

func (apiServer *server) describeProfile(profile core.Profile, currentSettings settings.Settings) profileResponse {
	hasSecret := func(secretID string) bool {
		storedPassword, err := apiServer.config.Passwords.Password(secretID)
		return err == nil && storedPassword != ""
	}
	return profileResponse{
		Profile: profile, HasPassword: hasSecret(profile.ID), AIAccess: currentSettings.AllowsAI(profile.ID),
		HasReadOnlyPassword: profile.ReadOnlyUser != "" && hasSecret(core.ReadOnlyUserSecretID(profile.ID)),
	}
}

// forgetAIAccess removes what AI access stored for a deleted profile.
func (apiServer *server) forgetAIAccess(profileID string) error {
	if apiServer.config.Settings != nil {
		if err := apiServer.config.Settings.SetAIAccess(profileID, false); err != nil {
			return err
		}
	}
	return apiServer.config.Passwords.DeletePassword(core.ReadOnlyUserSecretID(profileID))
}

// PUT /api/profiles/{id}/read-only-password { password } → 204 ("" deletes it).
func (apiServer *server) handleSetReadOnlyPassword(w http.ResponseWriter, r *http.Request) {
	profileID := r.PathValue("id")
	if _, found := apiServer.config.ProfileByID(profileID); !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+profileID)
		return
	}
	var request struct {
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	secretID := core.ReadOnlyUserSecretID(profileID)
	var err error
	if request.Password == "" {
		err = apiServer.config.Passwords.DeletePassword(secretID)
	} else {
		err = apiServer.config.Passwords.SetPassword(secretID, request.Password)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "keychain: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PUT /api/profiles/{id}/ai-access { enabled } → 204.
func (apiServer *server) handleSetAIAccess(w http.ResponseWriter, r *http.Request) {
	profileID := r.PathValue("id")
	profile, found := apiServer.config.ProfileByID(profileID)
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+profileID)
		return
	}
	if apiServer.config.Settings == nil {
		writeError(w, http.StatusNotImplemented, "settings are not available")
		return
	}
	var request struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	if request.Enabled {
		if !core.SupportsAI(profile.Kind) {
			writeError(w, http.StatusBadRequest, "this kind of connection has no AI access")
			return
		}
		if profile.Prod && profile.ReadOnlyUser == "" {
			writeError(w, http.StatusBadRequest, errProdNeedsReadOnlyUser)
			return
		}
	}
	if err := apiServer.config.Settings.SetAIAccess(profileID, request.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type readOnlyCheckResponse struct {
	// Checked is false when there is no read-only user, or only a real write could tell (S3).
	Checked bool `json:"checked"`
	// CanChange names what the user may change; empty = it can only read.
	CanChange []string `json:"canChange"`
	// Message is why the check failed, wholly or in part.
	Message string `json:"message,omitempty"`
}

// POST /api/profiles/{id}/ai-access/check asks the server what the saved read-only user may do; it never writes.
func (apiServer *server) handleCheckReadOnlyUser(w http.ResponseWriter, r *http.Request) {
	profile, found := apiServer.config.ProfileByID(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+r.PathValue("id"))
		return
	}
	response := readOnlyCheckResponse{CanChange: []string{}}
	opener, supported := apiServer.config.Openers[profile.Kind]
	if profile.ReadOnlyUser == "" || !supported || profile.Kind == core.KindS3 {
		writeJSON(w, http.StatusOK, response)
		return
	}
	checkCtx, cancelCheck := context.WithTimeout(r.Context(), testTimeout)
	defer cancelCheck()
	canChange, err := apiServer.writeRightsOfReadOnlyUser(checkCtx, opener, profile)
	response.Checked, response.CanChange = err == nil, append(response.CanChange, canChange...)
	if err != nil {
		response.Message = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

// asReadOnlyUser is the profile as AI tools connect with its read-only user.
func asReadOnlyUser(profile core.Profile) core.Profile {
	profile.User, profile.ReadOnly = profile.ReadOnlyUser, true
	profile.AWSProfile = "" // on S3 the read-only user is an access key, used instead of the AWS login
	return profile
}

func (apiServer *server) writeRightsOfReadOnlyUser(ctx context.Context, opener core.Opener, profile core.Profile) ([]string, error) {
	password, err := apiServer.config.Passwords.Password(core.ReadOnlyUserSecretID(profile.ID))
	if err != nil {
		return nil, fmt.Errorf("keychain: %w", err)
	}
	openedSource, err := opener(ctx, asReadOnlyUser(profile), password, "")
	if err != nil {
		return nil, err
	}
	defer openedSource.Close()
	checkable, canCheck := openedSource.(core.WriteRightsSource)
	if !canCheck {
		return nil, errors.New("this kind of connection cannot be checked")
	}
	return checkable.WriteRights(ctx)
}

// GET /api/ai-access → { command, arguments }
func (apiServer *server) handleAIAccess(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		Command   string   `json:"command"`
		Arguments []string `json:"arguments"`
	}{apiServer.config.AICommand, append([]string{}, apiServer.config.AIArguments...)})
}
