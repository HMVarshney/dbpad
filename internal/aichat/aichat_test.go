package aichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	openaioption "github.com/openai/openai-go/v3/option"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/settings"
	"dbpad/internal/source/pg"
	"dbpad/internal/store"
)

const testKey = "sk-ant-example-secret"

type savedPasswords map[string]string

func (passwords savedPasswords) Password(secretID string) (string, error) {
	return passwords[secretID], nil
}

func (passwords savedPasswords) SetPassword(secretID string, password string) error {
	passwords[secretID] = password
	return nil
}

func (passwords savedPasswords) DeletePassword(secretID string) error {
	delete(passwords, secretID)
	return nil
}

const defaultClaudeModel = "claude-opus-5-6"

// block is a content block of a fake answer: text, or a tool call with its input.
type block struct {
	text, tool string
	input      map[string]any
	// takenOverBy marks the point where another model continues.
	takenOverBy string
	// contextTokens is the size the whole request is reported with.
	contextTokens int
}

// fakeClaude answers each request with the next scripted answer and keeps the requests.
type fakeClaude struct {
	mutex    sync.Mutex
	answers  []func(w http.ResponseWriter)
	requests []map[string]json.RawMessage
	headers  []http.Header
}

func (claude *fakeClaude) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/models" {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[
			{"type":"model","id":"claude-haiku-4-5","display_name":"Example Small","created_at":"2025-10-01T00:00:00Z","lifecycle":"active","max_tokens":64000,"max_input_tokens":200000,"capabilities":{}},
			{"type":"model","id":"claude-opus-5-6","display_name":"Example Large","created_at":"2026-11-01T00:00:00Z","lifecycle":"active","max_tokens":128000,"max_input_tokens":1000000,
			 "capabilities":{"effort":{"supported":true,"medium":{"supported":true}},"thinking":{"supported":true,"types":{"adaptive":{"supported":true}}}}},
			{"type":"model","id":"claude-retired","display_name":"Gone","created_at":"2024-01-01T00:00:00Z","lifecycle":"retired","capabilities":{}}],"has_more":false}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var request map[string]json.RawMessage
	_ = json.Unmarshal(body, &request)
	claude.mutex.Lock()
	claude.requests, claude.headers = append(claude.requests, request), append(claude.headers, r.Header.Clone())
	if len(claude.answers) == 0 {
		claude.mutex.Unlock()
		http.Error(w, `{"type":"error","error":{"type":"invalid_request_error","message":"no more answers"}}`, http.StatusBadRequest)
		return
	}
	answer := claude.answers[0]
	claude.answers = claude.answers[1:]
	claude.mutex.Unlock()
	answer(w)
}

func answer(stopReason string, blocks ...block) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event map[string]any) {
			encodedEvent, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], encodedEvent)
		}
		contextTokens := 100
		for _, content := range blocks {
			contextTokens = max(contextTokens, content.contextTokens)
		}
		send(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "model": defaultClaudeModel,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": contextTokens, "output_tokens": 1}}})
		// thinking has to go back to Claude unchanged
		send(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
		send(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "signature_delta", "signature": "signed-thought"}})
		send(map[string]any{"type": "content_block_stop", "index": 0})
		for position, content := range blocks {
			index := position + 1
			if content.takenOverBy != "" {
				send(map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "fallback",
					"from": map[string]any{"model": defaultClaudeModel}, "to": map[string]any{"model": content.takenOverBy}, "trigger": map[string]any{"type": "refusal", "category": "cyber"}}})
			} else if content.tool == "" {
				send(map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "text", "text": ""}})
				send(map[string]any{"type": "content_block_delta", "index": index, "delta": map[string]any{"type": "text_delta", "text": content.text}})
			} else {
				encodedInput := []byte{} // a call without inputs streams none
				if content.input != nil {
					encodedInput, _ = json.Marshal(content.input)
				}
				send(map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("call_%d", index), "name": content.tool, "input": map[string]any{}}})
				send(map[string]any{"type": "content_block_delta", "index": index, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(encodedInput)}})
			}
			send(map[string]any{"type": "content_block_stop", "index": index})
		}
		send(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 20}})
		send(map[string]any{"type": "message_stop"})
	}
}

func runQuery(connection string, statement string) block {
	return block{tool: "run_query", input: map[string]any{"connection": connection, "sql": statement}}
}

// fixture is a chat on a real dbpad-mcp with two connections open to AI, and a fake Claude.
type fixture struct {
	service  *Service
	claude   *fakeClaude
	openAI   *fakeOpenAI
	settings *settings.Store
	port     int
	// storePath is the SQLite file with the chats.
	storePath string
	// toolsCommand starts dbpad-mcp with the fixture's files.
	toolsCommand []string
}

var programDirectory string

// builtProgram builds dbpad-mcp once for all tests: linking DuckDB takes seconds.
var builtProgram = sync.OnceValues(func() (string, error) {
	programPath := filepath.Join(programDirectory, "dbpad-mcp")
	if output, err := exec.Command("go", "build", "-o", programPath, "dbpad/cmd/dbpad-mcp").CombinedOutput(); err != nil {
		return "", fmt.Errorf("build dbpad-mcp: %w %s", err, output)
	}
	return programPath, nil
})

func TestMain(m *testing.M) {
	directory, err := os.MkdirTemp("", "dbpad-aichat-test")
	if err != nil {
		panic(err)
	}
	programDirectory = directory
	exitCode := m.Run()
	_ = os.RemoveAll(directory)
	os.Exit(exitCode)
}

func newFixture(t *testing.T, answers ...func(w http.ResponseWriter)) fixture {
	t.Helper()
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	directory := t.TempDir()
	programPath, err := builtProgram()
	if err != nil {
		t.Fatal(err)
	}
	profilesPath := filepath.Join(directory, "profiles.yaml")
	var profileLines strings.Builder
	profileLines.WriteString("profiles:\n")
	profileList := []core.Profile{{ID: "aichat-test-orders", Name: "Orders", Prod: true}, {ID: "aichat-test-events", Name: "Events"}}
	settingsStore := settings.NewStore(filepath.Join(directory, "settings.yaml"))
	for _, profile := range profileList {
		fmt.Fprintf(&profileLines, "  - {id: %s, name: %s, kind: postgres, host: 127.0.0.1, port: %d, database: postgres, user: dbpad, prod: %t, read_only_user: %s}\n",
			profile.ID, profile.Name, port, profile.Prod, map[bool]string{true: "dbpad", false: `""`}[profile.Prod])
		if err := settingsStore.SetAIAccess(profile.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(profilesPath, []byte(profileLines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	claude := &fakeClaude{answers: answers}
	storePath := filepath.Join(directory, "chats-test.db")
	chatStore, err := store.Open(storePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chatStore.Close() })
	claudeServer := httptest.NewServer(claude)
	t.Cleanup(claudeServer.Close)
	openAIModels := &fakeOpenAI{}
	openAIServer := httptest.NewServer(openAIModels)
	t.Cleanup(openAIServer.Close)
	toolsCommand := []string{programPath, "-shared-profiles", "", "-personal-profiles", profilesPath, "-data-dir", directory}
	service := New(Config{
		Passwords: savedPasswords{"ai:anthropic-api-key": testKey, "ai:openai-api-key": testOpenAIKey}, Chats: chatStore, ListProfiles: func() []core.Profile { return profileList },
		ClaudeOptions: []option.RequestOption{option.WithBaseURL(claudeServer.URL), option.WithMaxRetries(0)},
		OpenAIOptions: []openaioption.RequestOption{openaioption.WithBaseURL(openAIServer.URL), openaioption.WithMaxRetries(0)},
		Connect: func() (mcp.Transport, error) {
			command := exec.Command(toolsCommand[0], toolsCommand[1:]...)
			command.Stderr = os.Stderr
			return &mcp.CommandTransport{Command: command}, nil
		},
	})
	t.Cleanup(service.Close)
	return fixture{service: service, claude: claude, openAI: openAIModels, settings: settingsStore, port: port, storePath: storePath, toolsCommand: toolsCommand}
}

func (current fixture) ask(t *testing.T, conversationID string, text string) []Event {
	t.Helper()
	var events []Event
	if err := current.service.Ask(context.Background(), Question{ConversationID: conversationID, Text: text, OpenConnection: "Orders"}, func(event Event) error {
		events = append(events, event)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	encodedEvents, _ := json.Marshal(events)
	if strings.Contains(string(encodedEvents), testKey) || strings.Contains(string(encodedEvents), testOpenAIKey) {
		t.Fatal("the key is in the events")
	}
	return events
}

func messagesOf(t *testing.T, request map[string]json.RawMessage) []json.RawMessage {
	t.Helper()
	var messages []json.RawMessage
	if err := json.Unmarshal(request["messages"], &messages); err != nil {
		t.Fatal(err)
	}
	return messages
}

func TestAnswerAcrossTwoConnections(t *testing.T) {
	// what the environment says must not win over the key the user saved
	t.Setenv("ANTHROPIC_API_KEY", "sk-from-environment")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "token-from-environment")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	current := newFixture(t,
		answer("tool_use", block{text: "Looking."}, runQuery("Orders", "select 41 + 1 as answer"), runQuery("aichat-test-events", "select generate_series(1, 3)"), runQuery("Events", "drop table example")),
		answer("end_turn", block{text: "It is 42."}),
		answer("end_turn", block{text: "Still 42."}))

	events := current.ask(t, "", "what is the answer?")
	byType := map[string][]Event{}
	for _, event := range events {
		byType[event.Type] = append(byType[event.Type], event)
	}
	if events[0].Type != "started" || events[len(events)-1].Type != "done" || len(byType["tool"]) != 3 || len(byType["toolResult"]) != 3 {
		t.Fatalf("events %+v", events)
	}
	for _, event := range byType["tool"] {
		if wantsProduction := event.ID == "call_2"; event.Production != wantsProduction || event.SQL == "" || event.Connection != map[bool]string{true: "Orders", false: "Events"}[wantsProduction] {
			t.Errorf("tool %+v", event)
		}
	}
	wantedRows := map[string]int{"call_2": 1, "call_3": 3, "call_4": 0}
	for _, event := range byType["toolResult"] {
		if event.Rows != wantedRows[event.ID] || (event.Error != "") != (event.ID == "call_4") {
			t.Errorf("result %+v", event)
		}
	}
	current.ask(t, events[0].ConversationID, "sure?")

	requests := current.claude.requests
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	for _, header := range current.claude.headers {
		if header.Get("Authorization") != "Bearer "+testKey || header.Get("X-Api-Key") != "" {
			t.Errorf("credentials sent: %q %q", header.Get("Authorization"), header.Get("X-Api-Key"))
		}
	}
	second := string(requests[1]["messages"])
	for _, wanted := range []string{"signed-thought", `42`, "not allowed for AI access", `\"Orders\"`} {
		if !strings.Contains(second, wanted) {
			t.Errorf("the second request lacks %s: %s", wanted, second)
		}
	}
	// Claude rejects a changed history, so each request must repeat the one before exactly
	for index := 1; index < len(requests); index++ {
		earlier, later := messagesOf(t, requests[index-1]), messagesOf(t, requests[index])
		if len(later) <= len(earlier) {
			t.Fatalf("request %d has %d messages after %d", index, len(later), len(earlier))
		}
		for position := range earlier {
			if string(earlier[position]) != string(later[position]) {
				t.Errorf("message %d changed:\n%s\n%s", position, earlier[position], later[position])
			}
		}
		if string(requests[index-1]["system"]) != string(requests[index]["system"]) || string(requests[index-1]["tools"]) != string(requests[index]["tools"]) {
			t.Error("the instructions or tools changed")
		}
	}
	if tools := string(requests[0]["tools"]); strings.Count(tools, `"input_schema"`) != 12 || !strings.Contains(tools, "connection ID or name from list_connections") {
		t.Errorf("tools %s", tools)
	}
}

func TestStoppingEndsTheStatementAndDropsTheTurn(t *testing.T) {
	current := newFixture(t,
		answer("end_turn", block{text: "Hello."}),
		answer("tool_use", runQuery("Orders", "select pg_sleep(25)")),
		answer("end_turn", block{text: "Back."}))
	conversationID := current.ask(t, "", "hi")[0].ConversationID

	owner := coretest.MustOpenSession(t, pg.Open, core.Profile{ID: "owner", Name: "owner", Kind: core.KindPostgres, Host: "127.0.0.1", Port: current.port, Database: "postgres", User: "dbpad"})
	runningStatements := func() int64 {
		sink := &coretest.CollectingSink{}
		if _, err := owner.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), RowCap: 1,
			SQL: "select count(*) from pg_stat_activity where state = 'active' and wait_event = 'PgSleep' and usename = 'dbpad'"}, sink); err != nil {
			t.Fatal(err)
		}
		return sink.ReceivedRows[0][0].(int64)
	}
	waitFor := func(wanted int64) {
		t.Helper()
		for range 100 {
			if runningStatements() == wanted {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("running statements never became %d", wanted)
	}
	finished := make(chan []Event, 1)
	go func() { finished <- current.ask(t, conversationID, "slow one") }()
	waitFor(1)
	if err := current.service.Ask(context.Background(), Question{ConversationID: conversationID, Text: "x"}, nil); err != ErrBusy {
		t.Errorf("second question: %v", err)
	}
	current.service.Stop(conversationID)
	select {
	case events := <-finished:
		if last := events[len(events)-1]; last.Type != "error" || !last.Stopped {
			t.Errorf("last event %+v", last)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not stop")
	}
	waitFor(0)

	if events := current.ask(t, conversationID, "again"); events[len(events)-1].Type != "done" {
		t.Fatalf("after stopping: %+v", events)
	}
	last := messagesOf(t, current.claude.requests[2])
	if len(last) != 3 || strings.Contains(string(current.claude.requests[2]["messages"]), "slow one") {
		t.Errorf("the stopped turn was kept: %s", current.claude.requests[2]["messages"])
	}
}

func TestFailures(t *testing.T) {
	current := newFixture(t,
		func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
		},
		answer("refusal"),
		answer("max_tokens", runQuery("Orders", "select 1")),
		answer("max_tokens", block{text: "Long"}),
		answer("tool_use", runQuery("Events", "select 1")), answer("end_turn", block{text: "No access."}))
	conversationID := ""
	for _, wanted := range []string{"did not accept the API key", "declined", "too long"} {
		events := current.ask(t, conversationID, "question")
		conversationID = events[0].ConversationID
		if last := events[len(events)-1]; last.Type != "error" || last.Stopped || !strings.Contains(last.Message, wanted) {
			t.Errorf("%+v, want %q", last, wanted)
		}
		for _, event := range events {
			if event.Type == "tool" {
				t.Errorf("ran a tool of a cut answer: %+v", event)
			}
		}
	}
	if events := current.ask(t, conversationID, "question"); events[len(events)-1].Type != "done" || events[len(events)-1].Notice == "" {
		t.Errorf("cut answer: %+v", events)
	}
	if err := current.settings.SetAIAccess("aichat-test-events", false); err != nil {
		t.Fatal(err)
	}
	refusedCall := false
	for _, event := range current.ask(t, conversationID, "question") {
		refusedCall = refusedCall || event.Type == "toolResult" && strings.Contains(event.Error, "AI access is off")
	}
	if !refusedCall {
		t.Error("a connection that was turned off still answered")
	}
	if err := current.service.Ask(context.Background(), Question{ConversationID: "missing", Text: "x"}, nil); !errors.Is(err, store.ErrChatNotFound) {
		t.Errorf("unknown chat: %v", err)
	}
	if err := New(Config{Passwords: savedPasswords{}}).Ask(context.Background(), Question{Text: "x"}, nil); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestChatsAreSavedUntilDeleted(t *testing.T) {
	const marker = "zebra-crossing-marker"
	current := newFixture(t,
		answer("tool_use", block{text: "Looking."}, runQuery("Orders", "select '"+marker+"' as found")),
		answer("end_turn", block{text: "Found it."}),
		answer("end_turn", block{text: "Other work."}),
		answer("end_turn", block{text: "From the small model."}))
	ctx := context.Background()
	firstID := current.ask(t, "", "find the marker\nplease")[0].ConversationID
	secondID := current.ask(t, "", "other work")[0].ConversationID

	// a new service on the same file is what a restart of dbpad looks like
	restarted := New(current.service.config)
	t.Cleanup(restarted.Close)
	current.service = restarted
	chats, err := restarted.List(ctx)
	if err != nil || len(chats) != 2 || chats[0].ID != secondID || chats[1].Title != "find the marker" {
		t.Fatalf("chats %+v %v", chats, err)
	}
	_, turns, err := restarted.Get(ctx, firstID)
	if err != nil || len(turns) != 1 || turns[0].Question != "find the marker\nplease" {
		t.Fatalf("turns %+v %v", turns, err)
	}
	var shownEvents []Event
	if err := json.Unmarshal(turns[0].Events, &shownEvents); err != nil {
		t.Fatal(err)
	}
	var shownTypes []string
	for _, event := range shownEvents {
		shownTypes = append(shownTypes, event.Type)
	}
	if strings.Join(shownTypes, " ") != "text tool toolResult text done" {
		t.Errorf("saved events %v", shownTypes)
	}

	// another model continues the chat with the same history, without settings it does not know
	if err := restarted.Ask(ctx, Question{ConversationID: firstID, Text: "and now?", Provider: "anthropic", Model: "claude-haiku-4-5"}, func(Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	requests := current.claude.requests
	large, small := requests[1], requests[3]
	if string(large["model"]) != `"claude-opus-5-6"` || large["output_config"] == nil || large["thinking"] == nil || large["fallbacks"] == nil {
		t.Errorf("large model request %s %s %s %s", large["model"], large["output_config"], large["thinking"], large["fallbacks"])
	}
	if string(small["model"]) != `"claude-haiku-4-5"` || small["output_config"] != nil || small["thinking"] != nil || small["fallbacks"] != nil {
		t.Errorf("small model request %s %s %s %s", small["model"], small["output_config"], small["thinking"], small["fallbacks"])
	}
	// without this, a saved chat would fail for good once an update changes the instructions or tools
	if !strings.Contains(string(large["thinking"]), `"prefix_mismatch_behavior":"drop_block"`) || !strings.Contains(strings.Join(current.claude.headers[1].Values("Anthropic-Beta"), ","), "thinking-binding-controls-2026-08-01") {
		t.Errorf("thinking %s, beta %q", large["thinking"], current.claude.headers[1].Values("Anthropic-Beta"))
	}
	earlier, later := messagesOf(t, large), messagesOf(t, small)
	if len(later) != len(earlier)+2 {
		t.Fatalf("%d messages after %d", len(later), len(earlier))
	}
	for position := range earlier {
		if string(earlier[position]) != string(later[position]) {
			t.Errorf("message %d changed by saving:\n%s\n%s", position, earlier[position], later[position])
		}
	}
	if err := restarted.Update(ctx, secondID, "Renamed", "", ""); err != nil {
		t.Fatal(err)
	}
	if chats, _ = restarted.List(ctx); chats[0].Model != "claude-haiku-4-5" || chats[1].Title != "Renamed" || chats[1].Model != defaultClaudeModel {
		t.Errorf("chats after the changes %+v", chats)
	}

	fileHasMarker := func() bool {
		found := false
		for _, suffix := range []string{"", "-wal"} {
			content, _ := os.ReadFile(current.storePath + suffix)
			found = found || strings.Contains(string(content), marker)
		}
		return found
	}
	if !fileHasMarker() {
		t.Fatal("the saved chat is not in the file, so this test proves nothing")
	}
	if err := restarted.Delete(ctx, firstID); err != nil {
		t.Fatal(err)
	}
	if fileHasMarker() {
		t.Error("the deleted chat is still in the file")
	}
	if chats, _ = restarted.List(ctx); len(chats) != 1 || chats[0].ID != secondID {
		t.Errorf("after deleting: %+v", chats)
	}
}

func TestSeveralChatsAnswerAtOnceAndADeletedOneStaysDeleted(t *testing.T) {
	current := newFixture(t,
		answer("tool_use", runQuery("Orders", "select pg_sleep(20)")),
		answer("end_turn", block{text: "Quick."}))
	slowID := make(chan string, 1)
	finished := make(chan Event, 1)
	go func() {
		var lastEvent Event
		_ = current.service.Ask(context.Background(), Question{Text: "slow"}, func(event Event) error {
			if event.Type == "started" {
				lastEvent.ConversationID = event.ConversationID
			}
			if event.Type == "tool" {
				slowID <- lastEvent.ConversationID
			}
			if event.Type == "error" || event.Type == "done" {
				finished <- event
			}
			return nil
		})
	}()
	var deletedID string
	select {
	case deletedID = <-slowID:
	case <-time.After(20 * time.Second):
		t.Fatal("the slow chat never ran its query")
	}
	quickEvents := current.ask(t, "", "quick")
	if quickEvents[len(quickEvents)-1].Type != "done" || !current.service.IsRunning(deletedID) {
		t.Fatalf("the second chat had to wait: %+v", quickEvents)
	}
	if err := current.service.Delete(context.Background(), deletedID); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-finished:
		if !event.Stopped {
			t.Errorf("last event %+v", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deleting did not stop the chat")
	}
	if chats, err := current.service.List(context.Background()); err != nil || len(chats) != 1 || chats[0].ID != quickEvents[0].ConversationID {
		t.Errorf("chats %+v %v", chats, err)
	}
}

func TestAnswerTakenOverByAnotherModel(t *testing.T) {
	current := newFixture(t,
		answer("tool_use", block{text: "Starting."}, runQuery("Orders", "select 'declined-call'"), block{takenOverBy: "claude-example"}, runQuery("Orders", "select 'kept-call'")),
		answer("end_turn", block{text: "Done."}),
		answer("end_turn", block{text: "Later."}))
	events := current.ask(t, "", "question")
	encodedEvents, _ := json.Marshal(events)
	if shown := string(encodedEvents); strings.Contains(shown, "declined-call") || !strings.Contains(shown, "kept-call") {
		t.Errorf("events %s", shown)
	}
	if last := events[len(events)-1]; last.Type != "done" || !strings.Contains(last.Notice, "claude-example answered instead") {
		t.Errorf("last event %+v", last)
	}
	if err := current.service.Ask(context.Background(), Question{ConversationID: events[0].ConversationID, Text: "more", Provider: "anthropic", Model: "claude-haiku-4-5"}, func(Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for index, request := range current.claude.requests[1:] {
		sent := string(request["messages"])
		// the thinking of this fake answer belongs to the model that declined
		if strings.Contains(sent, "declined-call") || !strings.Contains(sent, "kept-call") || !strings.Contains(sent, `"type":"fallback"`) || !strings.Contains(sent, "Starting.") || strings.Count(sent, `"tool_result"`) != 1 {
			t.Errorf("request %d: %s", index+1, sent)
		}
		var answerBlocks struct {
			Content []struct{ Type string }
		}
		if err := json.Unmarshal(messagesOf(t, request)[1], &answerBlocks); err != nil || len(answerBlocks.Content) != 3 || answerBlocks.Content[1].Type != "fallback" {
			t.Errorf("request %d answer blocks %+v %v", index+1, answerBlocks, err)
		}
		if beta := strings.Join(current.claude.headers[index+1].Values("Anthropic-Beta"), ","); !strings.Contains(beta, "server-side-fallback-2026-07-01") {
			t.Errorf("request %d beta %q", index+1, beta)
		}
	}
}

func TestAQuestionThatBecomesTooLongIsStillAnswered(t *testing.T) {
	current := newFixture(t,
		answer("tool_use", block{text: "Much.", contextTokens: maxContextTokens + 1}, runQuery("Orders", "select 1")),
		answer("end_turn", block{text: "Enough.", contextTokens: maxContextTokens + 2}))
	events := current.ask(t, "", "question")
	if last := events[len(events)-1]; last.Type != "done" || !strings.Contains(last.Notice, "too long") {
		t.Errorf("last event %+v", last)
	}
	if first, second := current.claude.requests[0]["tool_choice"], string(current.claude.requests[1]["tool_choice"]); first != nil || !strings.Contains(second, `"none"`) {
		t.Errorf("tool choice %s, then %s", first, second)
	}
	events = current.ask(t, events[0].ConversationID, "one more")
	if last := events[len(events)-1]; last.Type != "error" || last.Message != ErrTooLong.Error() || len(current.claude.requests) != 2 {
		t.Errorf("last event %+v after %d requests", last, len(current.claude.requests))
	}
}
