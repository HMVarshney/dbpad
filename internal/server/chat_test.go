package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
	openaioption "github.com/openai/openai-go/v3/option"

	"dbpad/internal/aichat"
	"dbpad/internal/core"
	"dbpad/internal/store"
)

func TestChatKey(t *testing.T) {
	claudeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer good-key" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"type":"model","id":"claude-example","display_name":"Example","lifecycle":"active"}],"has_more":false}`)
	}))
	defer claudeServer.Close()
	openAIServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer good-key-two" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"type":"invalid_request_error","code":"invalid_api_key","message":"Incorrect API key provided: good-k**wo"}}`)
			return
		}
		fmt.Fprint(w, `{"object":"list","data":[{"id":"gpt-9-example","object":"model","created":1,"owned_by":"openai"}]}`)
	}))
	defer openAIServer.Close()
	chatStore, err := store.Open(filepath.Join(t.TempDir(), "chats-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer chatStore.Close()
	if err := chatStore.CreateChat(context.Background(), store.Chat{ID: "saved", Title: "Saved chat", Model: "claude-example", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := chatStore.AddChatTurn(context.Background(), "saved", store.ChatTurn{Question: "hi", Messages: []byte("[]"), Events: []byte("[]")}, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := chatStore.CreateChat(context.Background(), store.Chat{ID: "unanswered", Title: "Unanswered", Model: "claude-example", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	passwords := fakePasswords{map[string]string{}}
	chat := aichat.New(aichat.Config{Passwords: passwords, Chats: chatStore, ClaudeOptions: []option.RequestOption{option.WithBaseURL(claudeServer.URL), option.WithMaxRetries(0)},
		OpenAIOptions: []openaioption.RequestOption{openaioption.WithBaseURL(openAIServer.URL), openaioption.WithMaxRetries(0)}})
	handler := New(Config{Chat: chat, Passwords: passwords, ProfileByID: func(string) (core.Profile, bool) { return core.Profile{}, false }})
	expect := func(method string, path string, body string, wantedStatus int, wantedText string) {
		t.Helper()
		recorder := send(handler, method, path, body, nil)
		if recorder.Code != wantedStatus || !strings.Contains(recorder.Body.String(), wantedText) || strings.Contains(recorder.Body.String(), "good-key") {
			t.Errorf("%s %s %s: %d %s", method, path, body, recorder.Code, recorder.Body)
		}
	}
	expect("GET", "/api/chat", "", http.StatusOK, `{"id":"anthropic","name":"Anthropic","hasKey":false,"usesKey":true}`)
	expect("POST", "/api/chat/messages", `{"text":"hi"}`, http.StatusBadRequest, "API key")
	expect("GET", "/api/chat/models", "", http.StatusOK, `"providers":[]`)
	expect("PUT", "/api/chat/key", `{"provider":"anthropic","key":"bad-key"}`, http.StatusBadRequest, "did not accept")
	expect("GET", "/api/chat", "", http.StatusOK, `{"id":"anthropic","name":"Anthropic","hasKey":false,"usesKey":true}`)
	expect("PUT", "/api/chat/key", `{"provider":"anthropic","key":" good-key\n"}`, http.StatusNoContent, "")
	expect("GET", "/api/chat", "", http.StatusOK, `"provider":"anthropic","providers":[{"id":"anthropic","name":"Anthropic","hasKey":true,"usesKey":true},{"id":"openai","name":"OpenAI","hasKey":false,"usesKey":true}]`)
	expect("PUT", "/api/chat/claude-code", `{"enabled":true}`, http.StatusBadRequest, "not found") // not wired in this test
	expect("PUT", "/api/chat/key", `{"provider":"elsewhere","key":"x"}`, http.StatusBadRequest, "unknown provider")
	expect("PUT", "/api/chat/key", `{"provider":"openai","key":"bad-key"}`, http.StatusBadRequest, "OpenAI did not accept")
	expect("PUT", "/api/chat/key", `{"provider":"openai","key":"good-key-two"}`, http.StatusNoContent, "")
	expect("POST", "/api/chat/messages", `{"text":"hi","model":"claude-example"}`, http.StatusBadRequest, "belong together")
	expect("POST", "/api/chat/messages", `{"text":"  "}`, http.StatusBadRequest, "text is required")
	expect("POST", "/api/chat/messages", `{"text":"hi","conversationId":"missing"}`, http.StatusNotFound, "no longer exists")
	expect("POST", "/api/chat/stop", `{"conversationId":"missing"}`, http.StatusNoContent, "")
	expect("GET", "/api/chat/models", "", http.StatusOK, `[{"id":"claude-example","displayName":"Example"}]`)
	expect("GET", "/api/chat/models", "", http.StatusOK, `{"id":"openai","name":"OpenAI","models":[{"id":"gpt-9-example","displayName":"GPT-9 Example"}],"error":""}`)
	expect("GET", "/api/chats", "", http.StatusOK, `"title":"Saved chat"`)
	expect("PATCH", "/api/chats/saved", `{"title":"New name"}`, http.StatusNoContent, "")
	expect("PATCH", "/api/chats/saved", `{"provider":"openai","model":"gpt-9-example"}`, http.StatusNoContent, "")
	expect("GET", "/api/chats/saved", "", http.StatusOK, `"provider":"openai","model":"gpt-9-example"`)
	expect("GET", "/api/chats/saved", "", http.StatusOK, `"title":"New name"`)
	expect("GET", "/api/chats/saved", "", http.StatusOK, `"turns":[{"text":"hi","events":[]}]`)
	expect("PATCH", "/api/chats/missing", `{"title":"x"}`, http.StatusNotFound, "no longer exists")
	expect("DELETE", "/api/chats/saved", "", http.StatusNoContent, "")
	expect("GET", "/api/chats/saved", "", http.StatusNotFound, "no longer exists")
	expect("GET", "/api/chats", "", http.StatusOK, `"chats":[]`)
	expect("PUT", "/api/chat/key", `{"provider":"anthropic","key":""}`, http.StatusNoContent, "")
	expect("GET", "/api/chat", "", http.StatusOK, `"model":"gpt-6.3-astra","provider":"openai"`)
	expect("GET", "/api/chat", "", http.StatusOK, `{"id":"anthropic","name":"Anthropic","hasKey":false,"usesKey":true}`)
	if recorder := send(New(Config{}), "GET", "/api/chat", "", nil); recorder.Code != http.StatusServiceUnavailable {
		t.Errorf("without a chat: %d", recorder.Code)
	}
}
