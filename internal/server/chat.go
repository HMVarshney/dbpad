package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"dbpad/internal/aichat"
	"dbpad/internal/store"
)

func (apiServer *server) hasChat(w http.ResponseWriter) bool {
	if apiServer.config.Chat == nil {
		writeError(w, http.StatusServiceUnavailable, "the chat is not available")
		return false
	}
	return true
}

// GET /api/chat → { providers: [{ id, name, hasKey, usesKey }], provider, model }; a key itself is never returned.
func (apiServer *server) handleChatStatus(w http.ResponseWriter, _ *http.Request) {
	if !apiServer.hasChat(w) {
		return
	}
	providers, defaultProvider, defaultModel, err := apiServer.config.Chat.Providers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": providers, "provider": defaultProvider, "model": defaultModel})
}

// PUT /api/chat/key { provider, key } → 204; "" deletes it.
func (apiServer *server) handleSetChatKey(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Provider string `json:"provider"`
		Key      string `json:"key"`
	}
	if !apiServer.hasChat(w) || !decodeBody(w, r, &request) {
		return
	}
	err := apiServer.config.Chat.SetKey(r.Context(), request.Provider, strings.TrimSpace(request.Key))
	if errors.Is(err, aichat.ErrKeyRefused) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "save the API key: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PUT /api/chat/claude-code { enabled, programPath? } → 204; 400 says why the installed Claude Code cannot be used.
func (apiServer *server) handleUseClaudeCode(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Enabled     bool    `json:"enabled"`
		ProgramPath *string `json:"programPath"`
	}
	if !apiServer.hasChat(w) || !decodeBody(w, r, &request) {
		return
	}
	err := apiServer.config.Chat.UseClaudeCode(r.Context(), request.Enabled, request.ProgramPath)
	if errors.Is(err, aichat.ErrKeyRefused) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

const (
	maxChatMentions  = 20
	maxMentionTables = 20
)

// chatMention is a #name in a question, with the tables the page found for it.
type chatMention struct {
	Text   string `json:"text"`
	Tables []struct {
		ProfileID string `json:"profileId"`
		Database  string `json:"database"`
		Schema    string `json:"schema"`
		Name      string `json:"name"`
	} `json:"tables"`
	More bool `json:"more"`
}

// allowedMentions names only tables of connections opened to AI.
func (apiServer *server) allowedMentions(requested []chatMention) []aichat.Mention {
	var mentions []aichat.Mention
	currentSettings := apiServer.currentSettings()
	for _, mention := range requested[:min(len(requested), maxChatMentions)] {
		allowed := aichat.Mention{Text: mention.Text, Tables: []aichat.MentionedTable{}, More: mention.More || len(mention.Tables) > maxMentionTables}
		for _, table := range mention.Tables[:min(len(mention.Tables), maxMentionTables)] {
			if profile, found := apiServer.config.ProfileByID(table.ProfileID); found && currentSettings.AllowsAI(profile.ID) {
				allowed.Tables = append(allowed.Tables, aichat.MentionedTable{
					Connection: profile.Name, ConnectionID: profile.ID, Database: table.Database, Schema: table.Schema, Name: table.Name})
			}
		}
		mentions = append(mentions, allowed)
	}
	return mentions
}

// POST /api/chat/messages → NDJSON lines of aichat.Event.
func (apiServer *server) handleChatMessage(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ConversationID string        `json:"conversationId"`
		Text           string        `json:"text"`
		Provider       string        `json:"provider"`
		Model          string        `json:"model"`
		ProfileID      string        `json:"profileId"`
		Database       string        `json:"database"`
		Mentions       []chatMention `json:"mentions"`
	}
	if !apiServer.hasChat(w) || !decodeBody(w, r, &request) {
		return
	}
	if strings.TrimSpace(request.Text) == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	if (request.Provider == "") != (request.Model == "") {
		writeError(w, http.StatusBadRequest, "provider and model belong together")
		return
	}
	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	question := aichat.Question{ConversationID: request.ConversationID, Text: request.Text, Provider: request.Provider, Model: request.Model}
	// only a connection opened to AI is named to the model
	if profile, found := apiServer.config.ProfileByID(request.ProfileID); found {
		if apiServer.currentSettings().AllowsAI(profile.ID) {
			question.OpenConnection, question.OpenDatabase = profile.Name, request.Database
		}
	}
	question.Mentions = apiServer.allowedMentions(request.Mentions)
	encoder := json.NewEncoder(w)
	started := false
	err := apiServer.config.Chat.Ask(r.Context(), question, func(event aichat.Event) error {
		if !started {
			w.Header().Set("Content-Type", "application/x-ndjson")
			started = true
		}
		if err := encoder.Encode(event); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	})
	switch {
	case err == nil:
	case errors.Is(err, store.ErrChatNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, aichat.ErrBusy):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, aichat.ErrNoKey):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// POST /api/chat/stop { conversationId } → 204.
func (apiServer *server) handleChatStop(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ConversationID string `json:"conversationId"`
	}
	if !apiServer.hasChat(w) || !decodeBody(w, r, &request) {
		return
	}
	apiServer.config.Chat.Stop(request.ConversationID)
	w.WriteHeader(http.StatusNoContent)
}

type chatResponse struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	UpdatedAt time.Time `json:"updatedAt"`
	Running   bool      `json:"running"`
}

func (apiServer *server) describeChat(chat store.Chat) chatResponse {
	return chatResponse{ID: chat.ID, Title: chat.Title, Provider: chat.Provider, Model: chat.Model, UpdatedAt: chat.UpdatedAt, Running: apiServer.config.Chat.IsRunning(chat.ID)}
}

func writeChatError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrChatNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// GET /api/chat/models → { providers: [{ id, name, models: [{ id, displayName }], error }] }, for the user's keys.
func (apiServer *server) handleChatModels(w http.ResponseWriter, r *http.Request) {
	if !apiServer.hasChat(w) {
		return
	}
	models, err := apiServer.config.Chat.Models(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": models})
}

// GET /api/chats → { chats }, the last used first.
func (apiServer *server) handleListChats(w http.ResponseWriter, r *http.Request) {
	if !apiServer.hasChat(w) {
		return
	}
	savedChats, err := apiServer.config.Chat.List(r.Context())
	if err != nil {
		writeChatError(w, err)
		return
	}
	chats := make([]chatResponse, len(savedChats))
	for index, chat := range savedChats {
		chats[index] = apiServer.describeChat(chat)
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": chats})
}

// GET /api/chats/{chatId} → { chat, turns: [{ text, events }] }.
func (apiServer *server) handleGetChat(w http.ResponseWriter, r *http.Request) {
	if !apiServer.hasChat(w) {
		return
	}
	chat, savedTurns, err := apiServer.config.Chat.Get(r.Context(), r.PathValue("chatId"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	type turnResponse struct {
		Text   string          `json:"text"`
		Events json.RawMessage `json:"events"`
	}
	turns := make([]turnResponse, len(savedTurns))
	for index, turn := range savedTurns {
		turns[index] = turnResponse{Text: turn.Question, Events: turn.Events}
	}
	writeJSON(w, http.StatusOK, map[string]any{"chat": apiServer.describeChat(chat), "turns": turns})
}

// PATCH /api/chats/{chatId} { title?, provider?, model? } → 204.
func (apiServer *server) handleUpdateChat(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Title    string `json:"title"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if !apiServer.hasChat(w) || !decodeBody(w, r, &request) {
		return
	}
	if (request.Provider == "") != (request.Model == "") {
		writeError(w, http.StatusBadRequest, "provider and model belong together")
		return
	}
	if err := apiServer.config.Chat.Update(r.Context(), r.PathValue("chatId"), request.Title, request.Provider, request.Model); err != nil {
		writeChatError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/chats/{chatId} → 204.
func (apiServer *server) handleDeleteChat(w http.ResponseWriter, r *http.Request) {
	if !apiServer.hasChat(w) {
		return
	}
	if err := apiServer.config.Chat.Delete(r.Context(), r.PathValue("chatId")); err != nil {
		writeChatError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
