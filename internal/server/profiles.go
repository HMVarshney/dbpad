package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/profiles"
)

type profileResponse struct {
	core.Profile
	HasPassword bool `json:"hasPassword"`
	// AIAccess: AI tools may query the connection (this person's own setting).
	AIAccess            bool `json:"aiAccess"`
	HasReadOnlyPassword bool `json:"hasReadOnlyPassword"`
}

func (apiServer *server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	configuredProfiles := apiServer.config.ListProfiles()
	currentSettings := apiServer.currentSettings()
	profileResponses := make([]profileResponse, 0, len(configuredProfiles))
	for _, profile := range configuredProfiles {
		profileResponses = append(profileResponses, apiServer.describeProfile(profile, currentSettings))
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": profileResponses})
}

func (apiServer *server) handleSetPassword(w http.ResponseWriter, r *http.Request) {
	profileID := r.PathValue("id")
	if _, found := apiServer.config.ProfileByID(profileID); !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+profileID)
		return
	}
	var passwordRequest struct {
		Password string `json:"password"`
	}
	if !decodeBody(w, r, &passwordRequest) {
		return
	}
	var err error
	if passwordRequest.Password == "" {
		err = apiServer.config.Passwords.DeletePassword(profileID)
	} else {
		err = apiServer.config.Passwords.SetPassword(profileID, passwordRequest.Password)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "keychain: "+err.Error())
		return
	}
	// Open connections were made with the old password.
	apiServer.config.Runner.CloseProfile(profileID)
	w.WriteHeader(http.StatusNoContent)
}

// handleGetPassword returns the stored password; only an explicit show or copy asks for it.
func (apiServer *server) handleGetPassword(w http.ResponseWriter, r *http.Request) {
	profileID := r.PathValue("id")
	if _, found := apiServer.config.ProfileByID(profileID); !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+profileID)
		return
	}
	password, err := apiServer.config.Passwords.Password(profileID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "keychain: "+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"password": password})
}

// handleSetClipboard copies natively: the web view refuses a copy that follows a Keychain prompt.
func (apiServer *server) handleSetClipboard(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Text string `json:"text"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	if apiServer.config.SetClipboard == nil || !apiServer.config.SetClipboard(request.Text) {
		writeError(w, http.StatusServiceUnavailable, "the clipboard is not available")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// profileRequest is the body of create, update and test: the profile settings
// plus an optional password. A nil Password means "not provided".
type profileRequest struct {
	profiles.Input
	ID       string  `json:"id"`
	Password *string `json:"password"`
}

// writeRegistryError maps registry errors to HTTP statuses.
func writeRegistryError(w http.ResponseWriter, err error) {
	var validationError *profiles.ValidationError
	switch {
	case errors.As(err, &validationError):
		writeError(w, http.StatusBadRequest, validationError.Message)
	case errors.Is(err, profiles.ErrSharedProfile):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, profiles.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "saving profile: "+err.Error())
	}
}

func (apiServer *server) respondWithProfile(w http.ResponseWriter, status int, profile core.Profile) {
	writeJSON(w, status, apiServer.describeProfile(profile, apiServer.currentSettings()))
}

func (apiServer *server) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	var request profileRequest
	if !decodeBody(w, r, &request) {
		return
	}
	createdProfile, err := apiServer.config.Registry.Create(request.Input)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	if request.Password != nil && *request.Password != "" {
		if err := apiServer.config.Passwords.SetPassword(createdProfile.ID, *request.Password); err != nil {
			// Do not leave a profile behind that the user thinks has a password.
			_ = apiServer.config.Registry.Delete(createdProfile.ID)
			writeError(w, http.StatusInternalServerError, "keychain: "+err.Error())
			return
		}
	}
	apiServer.respondWithProfile(w, http.StatusCreated, createdProfile)
}

func (apiServer *server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	profileID := r.PathValue("id")
	var request profileRequest
	if !decodeBody(w, r, &request) {
		return
	}
	previousProfile, hadPrevious := apiServer.config.ProfileByID(profileID)
	if request.Prod && strings.TrimSpace(request.ReadOnlyUser) == "" && apiServer.currentSettings().AllowsAI(profileID) {
		writeError(w, http.StatusBadRequest, errProdNeedsReadOnlyUser)
		return
	}
	updatedProfile, err := apiServer.config.Registry.Update(profileID, request.Input)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	if hadPrevious && previousProfile.Kind != updatedProfile.Kind {
		// a database password must not become the secret of an S3 key, nor access carry over to another kind
		if err := apiServer.forgetAIAccess(profileID); err != nil {
			writeError(w, http.StatusInternalServerError, "forget the AI access of the previous kind: "+err.Error())
			return
		}
	}
	// Open sessions use the old settings (and password): close them. Open
	// transactions roll back.
	apiServer.config.Runner.CloseProfile(profileID)
	if !hadPrevious || pointsAtDifferentServer(previousProfile, updatedProfile) {
		// Cached listings and the name index describe the old server. A rename or
		// color change keeps them (rebuilding 200k names would be a waste).
		apiServer.forgetExplorerCache(profileID)
	}
	if request.Password != nil {
		var passwordErr error
		if *request.Password == "" {
			passwordErr = apiServer.config.Passwords.DeletePassword(profileID)
		} else {
			passwordErr = apiServer.config.Passwords.SetPassword(profileID, *request.Password)
		}
		if passwordErr != nil {
			writeError(w, http.StatusInternalServerError, "profile saved, but the keychain failed: "+passwordErr.Error())
			return
		}
	}
	apiServer.respondWithProfile(w, http.StatusOK, updatedProfile)
}

func (apiServer *server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	profileID := r.PathValue("id")
	if err := apiServer.config.Registry.Delete(profileID); err != nil {
		writeRegistryError(w, err)
		return
	}
	apiServer.config.Runner.CloseProfile(profileID)
	apiServer.forgetExplorerCache(profileID)
	if err := apiServer.forgetAIAccess(profileID); err != nil {
		writeError(w, http.StatusInternalServerError, "profile deleted, but removing its AI access failed: "+err.Error())
		return
	}
	if apiServer.config.Consoles != nil {
		// the connection's consoles are kept: the folder moves to the trash
		if err := apiServer.config.Consoles.MoveProfileToTrash(profileID); err != nil {
			writeError(w, http.StatusInternalServerError, "profile deleted, but moving its consoles to the trash failed: "+err.Error())
			return
		}
	}
	if err := apiServer.config.Passwords.DeletePassword(profileID); err != nil {
		writeError(w, http.StatusInternalServerError, "profile deleted, but the keychain failed: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testTimeout bounds a connection test.
const testTimeout = 10 * time.Second

type testResponse struct {
	OK            bool   `json:"ok"`
	ServerVersion string `json:"serverVersion,omitempty"`
	LatencyMs     int64  `json:"latencyMs"`
	Warning       string `json:"warning,omitempty"`
	Message       string `json:"message,omitempty"`
	// ReadOnlyCheck is what the read-only user may change; absent when another user was tested, or on S3.
	ReadOnlyCheck *readOnlyCheckResponse `json:"readOnlyCheck,omitempty"`
}

// testRequest tests the main user, or with AsReadOnlyUser the read-only one; Password is the tested user's.
type testRequest struct {
	profileRequest
	AsReadOnlyUser bool `json:"asReadOnlyUser"`
}

// versionSink keeps the first cell of the first row.
type versionSink struct{ firstCell string }

func (sink *versionSink) Columns([]core.Column) error { return nil }
func (sink *versionSink) Rows(rowBatch [][]any) error {
	if sink.firstCell == "" && len(rowBatch) > 0 && len(rowBatch[0]) > 0 {
		sink.firstCell = fmt.Sprint(rowBatch[0][0])
	}
	return nil
}

func (apiServer *server) handleTestProfile(w http.ResponseWriter, r *http.Request) {
	var request testRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if err := request.Input.Validate(); err != nil {
		writeRegistryError(w, err)
		return
	}
	opener, supported := apiServer.config.Openers[request.Kind]
	if !supported {
		writeError(w, http.StatusBadRequest, "no module for kind "+string(request.Kind))
		return
	}
	profile, secretID := request.Input.ToProfile(request.ID, "personal"), request.ID
	if request.AsReadOnlyUser {
		if profile.ReadOnlyUser == "" {
			writeError(w, http.StatusBadRequest, "no read-only user to test")
			return
		}
		profile, secretID = asReadOnlyUser(profile), core.ReadOnlyUserSecretID(request.ID)
	}
	password := ""
	switch {
	case request.Password != nil:
		password = *request.Password
	case request.ID != "":
		storedPassword, err := apiServer.config.Passwords.Password(secretID)
		if err != nil {
			writeJSON(w, http.StatusOK, testResponse{Message: "keychain: " + err.Error()})
			return
		}
		password = storedPassword
	}

	testCtx, cancelTest := context.WithTimeout(r.Context(), testTimeout)
	defer cancelTest()
	startedAt := time.Now()
	openedSource, err := opener(testCtx, profile, password, "")
	latency := time.Since(startedAt)
	if err != nil {
		writeJSON(w, http.StatusOK, testResponse{Message: err.Error()})
		return
	}
	defer openedSource.Close()

	response := testResponse{OK: true, LatencyMs: latency.Milliseconds()}
	if versioned, isVersioned := openedSource.(core.VersionedSource); isVersioned {
		response.ServerVersion = versioned.ServerVersion()
		if !versioned.VersionSupported() {
			response.Warning = fmt.Sprintf("dbpad supports ClickHouse 25.8; server is %s", response.ServerVersion)
		}
	} else if sqlSource, isSQL := openedSource.(core.SQLSource); isSQL {
		// Best effort: a failure here does not fail the test.
		if session, err := sqlSource.OpenSession(testCtx); err == nil {
			versionResult := &versionSink{}
			_, _ = session.Query(testCtx, core.QueryRequest{QueryID: "dbpad-test-version", SQL: "select version()", RowCap: 1}, versionResult)
			response.ServerVersion = versionResult.firstCell
			_ = session.Close()
		}
	}
	if checkable, canCheck := openedSource.(core.WriteRightsSource); canCheck && request.AsReadOnlyUser {
		canChange, err := checkable.WriteRights(testCtx)
		response.ReadOnlyCheck = &readOnlyCheckResponse{Checked: err == nil, CanChange: append([]string{}, canChange...)}
		if err != nil {
			response.ReadOnlyCheck.Message = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, response)
}
