// Package server is dbpad's request handler: the JSON/NDJSON API described in
// docs/api.md plus the static UI. The native app serves it in-process as the
// webview's asset handler; there is no app-level authentication (credentials
// are per database connection).
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"dbpad/internal/aichat"
	"dbpad/internal/consoles"
	"dbpad/internal/core"
	"dbpad/internal/jobs"
	"dbpad/internal/profiles"
	"dbpad/internal/store"
)

// maxRequestBodyBytes bounds every request body.
const maxRequestBodyBytes = 10 << 20

const contentSecurityPolicy = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'"

// QueryRunner is the part of *core.Manager the server uses.
type QueryRunner interface {
	Run(ctx context.Context, sessionID string, profileID string, database string, request core.QueryRequest, sink core.ResultSink) (core.QuerySummary, error)
	// WithSession runs use on the tab's session (for result-grid edits).
	WithSession(ctx context.Context, sessionID string, profileID string, database string, use func(core.SQLSession) error) error
	Cancel(ctx context.Context, queryID string) error
	CloseSession(sessionID string)
	CloseProfile(profileID string)
}

// PasswordStore reads and writes profile passwords (the Keychain).
type PasswordStore interface {
	Password(profileID string) (string, error)
	SetPassword(profileID string, password string) error
	DeletePassword(profileID string) error
}

// ProfileRegistry changes the personal profiles (internal/profiles.Registry).
type ProfileRegistry interface {
	Create(input profiles.Input) (core.Profile, error)
	Update(profileID string, input profiles.Input) (core.Profile, error)
	Delete(profileID string) error
}

// HistoryStore records and searches query history.
type HistoryStore interface {
	AddHistory(ctx context.Context, entry store.HistoryEntry) (int64, error)
	SearchHistory(ctx context.Context, profileID string, searchText string, limit int) ([]store.HistoryEntry, error)
}

// Config wires the server's dependencies.
type Config struct {
	Runner       QueryRunner
	ListProfiles func() []core.Profile
	ProfileByID  func(profileID string) (core.Profile, bool)
	// Registry and Openers enable the profile management endpoints.
	Registry ProfileRegistry
	Openers  map[core.Kind]core.Opener
	// Schemas serves the object explorer endpoints (the *core.Manager).
	Schemas     SchemaProvider
	Passwords   PasswordStore
	History     HistoryStore
	StaticFiles fs.FS
	// Settings is settings.yaml (the Postgres binaries folder); nil = defaults only.
	Settings SettingsStore
	// AICommand is the path of the dbpad-mcp program ("" = not installed next to the app).
	AICommand string
	// AIArguments make dbpad-mcp read the same files as this app, when they are not the default ones.
	AIArguments []string
	// Chat answers questions with Claude; nil = the chat endpoints answer 503.
	Chat *aichat.Service
	// Dialogs are the native open/save dialogs (main.go passes the Wails ones).
	Dialogs FileDialogs
	// SetClipboard puts text on the system clipboard; nil = no window (tests).
	SetClipboard func(text string) bool
	// SetWindowTheme colours the native title bar and checks the mode in View > Theme; nil = no window (tests).
	SetWindowTheme func(theme WindowTheme, mode ThemeMode)
	// Jobs runs restore/export/result-export in the background; New creates
	// one when nil. main.go passes its own to cancel jobs on quit.
	Jobs *jobs.Registry
	// KeyValues serves the Redis endpoints (the *core.Manager); nil = they answer 422.
	KeyValues KeyValueProvider
	// Files serves the S3 endpoints (the *core.Manager); nil = they answer 422.
	Files FileProvider
	// BufferedResponses: the web view gets a response only once it is complete (Windows), so streams go out in rounds (rounds.go).
	BufferedResponses bool
	// Consoles stores query consoles as .sql files; nil = the console endpoints answer 503.
	Consoles *consoles.Store
}

type server struct {
	config Config
	jobs   *jobs.Registry
	// foreignKeys caches /foreign-keys answers until the explorer refreshes.
	foreignKeys foreignKeyCache
	// rounds is used with BufferedResponses only.
	rounds roundStreams
}

// New returns the handler for the API and the static UI.
func New(config Config) http.Handler {
	apiServer := &server{config: config, jobs: config.Jobs, rounds: roundStreams{byID: map[string]*roundStream{}}}
	if apiServer.jobs == nil {
		apiServer.jobs = jobs.NewRegistry()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/tools", apiServer.handleTools)
	mux.HandleFunc("GET /api/settings", apiServer.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", apiServer.handlePutSettings)
	mux.HandleFunc("PUT /api/window/theme", apiServer.handleWindowTheme)
	mux.HandleFunc("POST /api/dialog/open", apiServer.handleDialogOpen)
	mux.HandleFunc("POST /api/dialog/save", apiServer.handleDialogSave)
	mux.HandleFunc("POST /api/dump/inspect", apiServer.handleDumpInspect)
	mux.HandleFunc("POST /api/jobs/restore", apiServer.handleRestore)
	mux.HandleFunc("POST /api/jobs/export", apiServer.handleExport)
	mux.HandleFunc("POST /api/jobs/export-data", apiServer.handleExportData)
	mux.HandleFunc("GET /api/jobs/{id}/events", apiServer.streamed(apiServer.handleJobEvents))
	mux.HandleFunc("POST /api/jobs/{id}/cancel", apiServer.handleJobCancel)
	mux.HandleFunc("POST /api/files/write", apiServer.handleFileWrite)
	mux.HandleFunc("GET /api/profiles", apiServer.handleListProfiles)
	mux.HandleFunc("POST /api/profiles", apiServer.handleCreateProfile)
	mux.HandleFunc("POST /api/profiles/test", apiServer.handleTestProfile)
	mux.HandleFunc("PUT /api/profiles/{id}", apiServer.handleUpdateProfile)
	mux.HandleFunc("DELETE /api/profiles/{id}", apiServer.handleDeleteProfile)
	mux.HandleFunc("PUT /api/profiles/{id}/password", apiServer.handleSetPassword)
	mux.HandleFunc("GET /api/profiles/{id}/password", apiServer.handleGetPassword)
	mux.HandleFunc("PUT /api/profiles/{id}/read-only-password", apiServer.handleSetReadOnlyPassword)
	mux.HandleFunc("PUT /api/profiles/{id}/ai-access", apiServer.handleSetAIAccess)
	mux.HandleFunc("POST /api/profiles/{id}/ai-access/check", apiServer.handleCheckReadOnlyUser)
	mux.HandleFunc("GET /api/ai-access", apiServer.handleAIAccess)
	mux.HandleFunc("GET /api/chat", apiServer.handleChatStatus)
	mux.HandleFunc("PUT /api/chat/key", apiServer.handleSetChatKey)
	mux.HandleFunc("PUT /api/chat/claude-code", apiServer.handleUseClaudeCode)
	mux.HandleFunc("POST /api/chat/messages", apiServer.streamed(apiServer.handleChatMessage))
	mux.HandleFunc("POST /api/chat/stop", apiServer.handleChatStop)
	mux.HandleFunc("GET /api/chat/models", apiServer.handleChatModels)
	mux.HandleFunc("GET /api/chats", apiServer.handleListChats)
	mux.HandleFunc("GET /api/chats/{chatId}", apiServer.handleGetChat)
	mux.HandleFunc("PATCH /api/chats/{chatId}", apiServer.handleUpdateChat)
	mux.HandleFunc("DELETE /api/chats/{chatId}", apiServer.handleDeleteChat)
	mux.HandleFunc("POST /api/clipboard", apiServer.handleSetClipboard)
	mux.HandleFunc("POST /api/statements", apiServer.handleStatements)
	mux.HandleFunc("POST /api/query", apiServer.streamed(apiServer.handleQuery))
	mux.HandleFunc("GET /api/streams/{streamId}", apiServer.handleNextRound)
	mux.HandleFunc("POST /api/query/cancel", apiServer.handleCancel)
	mux.HandleFunc("POST /api/session/close", apiServer.handleSessionClose)
	mux.HandleFunc("POST /api/edit/describe", apiServer.handleEditDescribe)
	mux.HandleFunc("POST /api/edit/preview", apiServer.handleEditPreview)
	mux.HandleFunc("POST /api/edit/apply", apiServer.handleEditApply)
	mux.HandleFunc("GET /api/profiles/{id}/databases", apiServer.handleDatabases)
	mux.HandleFunc("GET /api/profiles/{id}/schemas", apiServer.handleSchemas)
	mux.HandleFunc("GET /api/profiles/{id}/objects", apiServer.handleObjects)
	mux.HandleFunc("GET /api/profiles/{id}/search", apiServer.handleSearch)
	mux.HandleFunc("GET /api/profiles/{id}/object", apiServer.handleObject)
	mux.HandleFunc("GET /api/profiles/{id}/definition", apiServer.handleDefinition)
	mux.HandleFunc("GET /api/profiles/{id}/foreign-keys", apiServer.handleForeignKeys)
	mux.HandleFunc("POST /api/profiles/{id}/estimate", apiServer.handleEstimate)
	mux.HandleFunc("GET /api/profiles/{id}/activity", apiServer.handleActivity)
	mux.HandleFunc("POST /api/profiles/{id}/activity/cancel", apiServer.handleActivityCancel)
	mux.HandleFunc("POST /api/profiles/{id}/refresh", apiServer.handleRefreshListing)
	mux.HandleFunc("POST /api/profiles/{id}/index/refresh", apiServer.handleRefreshIndex)
	mux.HandleFunc("GET /api/profiles/{id}/consoles", apiServer.handleListConsoles)
	mux.HandleFunc("POST /api/profiles/{id}/consoles", apiServer.handleCreateConsole)
	mux.HandleFunc("GET /api/consoles/{consoleId}", apiServer.handleGetConsole)
	mux.HandleFunc("PUT /api/consoles/{consoleId}", apiServer.handleSaveConsole)
	mux.HandleFunc("PATCH /api/consoles/{consoleId}", apiServer.handleUpdateConsole)
	mux.HandleFunc("DELETE /api/consoles/{consoleId}", apiServer.handleDeleteConsole)
	mux.HandleFunc("GET /api/profiles/{id}/redis/databases", apiServer.handleRedisDatabases)
	mux.HandleFunc("GET /api/profiles/{id}/redis/keys", apiServer.handleRedisKeys)
	mux.HandleFunc("GET /api/profiles/{id}/redis/key", apiServer.handleRedisKey)
	mux.HandleFunc("POST /api/profiles/{id}/redis/value", apiServer.handleRedisValue)
	mux.HandleFunc("POST /api/profiles/{id}/redis/edit/preview", apiServer.handleRedisEditPreview)
	mux.HandleFunc("POST /api/profiles/{id}/redis/edit/apply", apiServer.handleRedisEditApply)
	mux.HandleFunc("POST /api/profiles/{id}/redis/command", apiServer.handleRedisCommand)
	mux.HandleFunc("GET /api/profiles/{id}/files", apiServer.handleFiles)
	mux.HandleFunc("GET /api/profiles/{id}/files/describe", apiServer.handleFilesDescribe)
	mux.HandleFunc("GET /api/profiles/{id}/files/content", apiServer.handleFilesContent)
	mux.HandleFunc("POST /api/profiles/{id}/files/refresh", apiServer.handleFilesRefresh)
	mux.HandleFunc("GET /api/history", apiServer.handleHistory)
	mux.HandleFunc("/", apiServer.handleStatic)
	return apiServer.guard(mux)
}

// recoverPanic is deferred around handlers: it logs a panic and answers with an error.
func recoverPanic(w http.ResponseWriter, r *http.Request) {
	if panicValue := recover(); panicValue != nil {
		log.Printf("dbpad: panic in %s %s: %v\n%s", r.Method, r.URL.Path, panicValue, debug.Stack())
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("dbpad hit an internal error (details in dbpad.log): %v", panicValue))
	}
}

// guard sets the response headers and bounds the request body.
func (apiServer *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		// the file write streams the client's serialized rows (any size) straight to disk
		if r.URL.Path != "/api/files/write" {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		}
		// Wails calls this handler in a plain goroutine: without the recover a panic would end the whole app
		defer recoverPanic(w, r)
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"message": message})
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

// handleStatic serves the UI; unknown extension-less paths fall back to
// index.html so client-side routes work.
func (apiServer *server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	filePath := strings.TrimPrefix(r.URL.Path, "/")
	if filePath == "" || !fs.ValidPath(filePath) {
		filePath = "index.html"
	}
	if fileInfo, err := fs.Stat(apiServer.config.StaticFiles, filePath); err != nil || fileInfo.IsDir() {
		if strings.Contains(filePath[strings.LastIndex(filePath, "/")+1:], ".") {
			http.NotFound(w, r)
			return
		}
		filePath = "index.html"
	}
	if filePath == "index.html" {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("Cache-Control", "no-cache")
	}
	fileContent, err := fs.ReadFile(apiServer.config.StaticFiles, filePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, filePath, time.Time{}, bytes.NewReader(fileContent))
}
