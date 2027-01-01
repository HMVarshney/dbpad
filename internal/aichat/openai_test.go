package aichat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

const testOpenAIKey = "sk-openai-example-secret"

// fakeOpenAI answers each request with the next scripted answer and keeps the requests.
type fakeOpenAI struct {
	mutex    sync.Mutex
	answers  []func(w http.ResponseWriter)
	requests []map[string]json.RawMessage
	headers  []http.Header
}

func (fake *fakeOpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/models" {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[
			{"id":"gpt-6.2-sol","created":20},{"id":"gpt-6.3-astra","created":30},{"id":"gpt-6.3-astra-2026-11-20","created":30},{"id":"gpt-5.4-mini","created":10},
			{"id":"gpt-image-2","created":40},{"id":"gpt-5-realtime","created":40},{"id":"gpt-4o","created":5},{"id":"text-embedding-3-large","created":4},{"id":"whisper-1","created":3}]}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var request map[string]json.RawMessage
	_ = json.Unmarshal(body, &request)
	fake.mutex.Lock()
	fake.requests, fake.headers = append(fake.requests, request), append(fake.headers, r.Header.Clone())
	if len(fake.answers) == 0 {
		fake.mutex.Unlock()
		openAIError(http.StatusBadRequest, "test", "no more answers")(w)
		return
	}
	answer := fake.answers[0]
	fake.answers = fake.answers[1:]
	fake.mutex.Unlock()
	answer(w)
}

func openAIError(statusCode int, code string, message string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "test", "code": code, "message": message}})
	}
}

// openAIAnswer streams an answer that starts with encrypted reasoning. outcome is the last event, such as "completed".
func openAIAnswer(outcome string, details map[string]any, blocks ...block) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event map[string]any) {
			encodedEvent, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], encodedEvent)
		}
		output := []any{map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "encrypted_content": "sealed-thought"}}
		for index, content := range blocks {
			if content.tool != "" {
				encodedInput := []byte{}
				if content.input != nil {
					encodedInput, _ = json.Marshal(content.input)
				}
				output = append(output, map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", index), "call_id": fmt.Sprintf("call_%d", index), "name": content.tool, "arguments": string(encodedInput), "status": "completed"})
				continue
			}
			send(map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "output_index": index, "content_index": 0, "delta": content.text})
			output = append(output, map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "status": "completed", "phase": "final_answer",
				"content": []any{map[string]any{"type": "output_text", "text": content.text, "annotations": []any{}}}})
		}
		response := map[string]any{"id": "resp_1", "object": "response", "status": outcome, "output": output, "usage": map[string]any{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120}}
		for field, value := range details {
			response[field] = value
		}
		send(map[string]any{"type": "response." + outcome, "response": response})
	}
}

func (current fixture) askModel(t *testing.T, conversationID string, text string, providerID string, model string) []Event {
	t.Helper()
	var events []Event
	if err := current.service.Ask(context.Background(), Question{ConversationID: conversationID, Text: text, Provider: providerID, Model: model}, func(event Event) error {
		events = append(events, event)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return events
}

func itemsOf(t *testing.T, request map[string]json.RawMessage) []json.RawMessage {
	t.Helper()
	var items []json.RawMessage
	if err := json.Unmarshal(request["input"], &items); err != nil {
		t.Fatalf("%v: %s", err, request["input"])
	}
	return items
}

func TestOpenAIAnswersWithTheSameTools(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-from-environment")
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("OPENAI_ORG_ID", "org-from-environment")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-From-Environment: yes")
	current := newFixture(t)
	current.openAI.answers = []func(w http.ResponseWriter){
		openAIAnswer("completed", nil, block{text: "Looking."}, runQuery("Orders", "select 41 + 1 as answer"), runQuery("Events", "drop table example")),
		openAIAnswer("completed", nil, block{text: "It is 42."}),
		openAIAnswer("completed", nil, block{text: "Still 42."}),
	}
	events := current.askModel(t, "", "what is the answer?", "openai", "gpt-6.3-astra")
	var shown []string
	for _, event := range events {
		shown = append(shown, fmt.Sprintf("%s%s%d%t", event.Type, event.Connection, event.Rows, event.Error != ""))
	}
	if got := strings.Join(shown[:5], " "); got != "started0false text0false text0false toolOrders0false toolEvents0false" || len(events) != 9 || events[8].Type != "done" {
		t.Fatalf("events %v", shown)
	}
	current.askModel(t, events[0].ConversationID, "sure?", "openai", "gpt-6.3-astra")

	requests := current.openAI.requests
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	for index, request := range requests {
		header := current.openAI.headers[index]
		if header.Get("Authorization") != "Bearer "+testOpenAIKey || header.Get("OpenAI-Organization") != "" || header.Get("X-From-Environment") != "" {
			t.Errorf("request %d headers %v", index, header)
		}
		if string(request["store"]) != "false" || request["previous_response_id"] != nil || strings.Count(string(request["tools"]), `"strict":false`) != 12 {
			t.Errorf("request %d: store %s, tools %s", index, request["store"], request["tools"])
		}
		if index == 0 {
			continue
		}
		earlier, later := itemsOf(t, requests[index-1]), itemsOf(t, request)
		for position := range earlier {
			if string(earlier[position]) != string(later[position]) {
				t.Errorf("item %d changed:\n%s\n%s", position, earlier[position], later[position])
			}
		}
	}
	second := string(requests[1]["input"])
	for _, wanted := range []string{`"encrypted_content":"sealed-thought"`, `"phase":"final_answer"`, `"call_id":"call_1"`, "42", "not allowed for AI access"} {
		if !strings.Contains(second, wanted) {
			t.Errorf("the second request lacks %s: %s", wanted, second)
		}
	}
	if items := itemsOf(t, requests[1]); len(items) != 8 {
		t.Errorf("%d items: %s", len(items), second)
	}
}

func TestChatContinuesWithTheOtherProvider(t *testing.T) {
	current := newFixture(t,
		answer("tool_use", block{text: "Checking."}, runQuery("Orders", "select 'claude-row'")),
		answer("end_turn", block{text: "Claude says so."}),
		answer("end_turn", block{text: "Back with Claude."}),
		answer("end_turn", block{text: "And again."}))
	current.openAI.answers = []func(w http.ResponseWriter){
		openAIAnswer("completed", nil, block{text: "Mine too."}, runQuery("Events", "select 'openai-row'")),
		openAIAnswer("completed", nil, block{text: "OpenAI says so."}),
	}
	conversationID := current.askModel(t, "", "first", "anthropic", defaultClaudeModel)[0].ConversationID
	if events := current.askModel(t, conversationID, "second", "openai", "gpt-6.2-sol"); events[len(events)-1].Type != "done" {
		t.Fatalf("with OpenAI: %+v", events)
	}
	translated := string(current.openAI.requests[0]["input"])
	for _, wanted := range []string{"first", "Checking.", `"type":"function_call"`, `"type":"function_call_output"`, "claude-row", "Claude says so.", "second"} {
		if !strings.Contains(translated, wanted) {
			t.Errorf("OpenAI does not see %s: %s", wanted, translated)
		}
	}
	if strings.Contains(translated, "signed-thought") || strings.Contains(translated, "thinking") {
		t.Errorf("OpenAI got Claude's thinking: %s", translated)
	}
	for _, text := range []string{"third", "fourth"} {
		if events := current.askModel(t, conversationID, text, "anthropic", defaultClaudeModel); events[len(events)-1].Type != "done" {
			t.Fatalf("back with Claude: %+v", events)
		}
	}
	third := messagesOf(t, current.claude.requests[2])
	sent := string(current.claude.requests[2]["messages"])
	for _, wanted := range []string{"signed-thought", "claude-row", "Mine too.", "openai-row", "OpenAI says so.", "third"} {
		if !strings.Contains(sent, wanted) {
			t.Errorf("Claude does not see %s: %s", wanted, sent)
		}
	}
	if strings.Contains(sent, "sealed-thought") {
		t.Error("Claude got OpenAI's reasoning")
	}
	for position, message := range third {
		if wantedRole := map[bool]string{true: `"role":"user"`, false: `"role":"assistant"`}[position%2 == 0]; !strings.Contains(string(message), wantedRole) {
			t.Errorf("message %d is not %s: %s", position, wantedRole, message)
		}
	}
	for position, message := range messagesOf(t, current.claude.requests[3])[:len(third)] {
		if string(message) != string(third[position]) {
			t.Errorf("translated message %d changed:\n%s\n%s", position, third[position], message)
		}
	}
	if chats, err := current.service.List(context.Background()); err != nil || chats[0].Provider != "anthropic" {
		t.Errorf("chats %+v %v", chats, err)
	}
}

func TestOpenAIFailures(t *testing.T) {
	current := newFixture(t)
	refusal := map[string]any{"output": []any{map[string]any{"type": "message", "id": "m", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "refusal", "refusal": "No."}}}}}
	current.openAI.answers = []func(w http.ResponseWriter){
		openAIError(http.StatusUnauthorized, "invalid_api_key", "Incorrect API key"),
		openAIError(http.StatusTooManyRequests, "insufficient_quota", "You exceeded your current quota"),
		openAIError(http.StatusBadRequest, "context_length_exceeded", "too many tokens"),
		openAIAnswer("completed", refusal),
		openAIAnswer("failed", map[string]any{"error": map[string]any{"code": "server_error", "message": "Something broke"}}),
		openAIAnswer("incomplete", map[string]any{"incomplete_details": map[string]any{"reason": "max_output_tokens"}}, runQuery("Orders", "select 1")),
		func(w http.ResponseWriter) { w.Header().Set("Content-Type", "text/event-stream") },
		openAIAnswer("incomplete", map[string]any{"incomplete_details": map[string]any{"reason": "max_output_tokens"}}, block{text: "Half"}),
		openAIError(http.StatusBadRequest, "invalid_encrypted_content", "could not be verified"),
		openAIAnswer("completed", nil, block{text: "Fine."}),
	}
	conversationID := ""
	for _, wanted := range []string{"OpenAI did not accept the API key", "exceeded your current quota", "too long for this model", "declined", "Something broke", "ask for less", "broke off"} {
		events := current.askModel(t, conversationID, "question", "openai", "gpt-6.3-astra")
		conversationID = events[0].ConversationID
		if last := events[len(events)-1]; last.Type != "error" || !strings.Contains(last.Message, wanted) {
			t.Errorf("%+v, want %q", last, wanted)
		}
	}
	if events := current.askModel(t, conversationID, "question", "openai", "gpt-6.3-astra"); events[len(events)-1].Notice != answerCutShort {
		t.Errorf("cut answer %+v", events)
	}
	// after a change of key the reasoning of the other account is left out
	if events := current.askModel(t, conversationID, "other key", "openai", "gpt-6.3-astra"); events[len(events)-1].Type != "done" {
		t.Errorf("other key %+v", events)
	}
	lastRequests := current.openAI.requests[len(current.openAI.requests)-2:]
	if !strings.Contains(string(lastRequests[0]["input"]), "sealed-thought") || strings.Contains(string(lastRequests[1]["input"]), "sealed-thought") || !strings.Contains(string(lastRequests[1]["input"]), "Half") {
		t.Errorf("requests %s\n%s", lastRequests[0]["input"], lastRequests[1]["input"])
	}
}

func TestModelsOfAllProviders(t *testing.T) {
	current := newFixture(t)
	lists, err := current.service.Models(context.Background())
	if err != nil || len(lists) != 2 || len(lists[0].Models) != 2 || lists[0].Error != "" {
		t.Fatalf("%+v %v", lists, err)
	}
	var openAINames []string
	for _, model := range lists[1].Models {
		openAINames = append(openAINames, model.DisplayName)
	}
	if got := strings.Join(openAINames, ", "); got != "GPT-6.3 Astra, GPT-6.2 Sol, GPT-5.4 Mini" {
		t.Errorf("OpenAI models: %s", got)
	}
	if err := current.service.SetKey(context.Background(), "openai", ""); err != nil {
		t.Fatal(err)
	}
	if lists, err = current.service.Models(context.Background()); err != nil || len(lists) != 1 || lists[0].ID != "anthropic" {
		t.Errorf("after removing a key: %+v %v", lists, err)
	}
	if err := current.service.Ask(context.Background(), Question{Text: "x", Provider: "openai", Model: "gpt-6.3-astra"}, nil); err == nil || !strings.Contains(err.Error(), "for OpenAI") {
		t.Errorf("without a key: %v", err)
	}
}

func TestCallsWithoutInputsAndEmptyAnswers(t *testing.T) {
	listConnections := block{tool: "list_connections"}
	emptyObject := block{tool: "list_connections", input: map[string]any{}}
	current := newFixture(t,
		answer("tool_use", listConnections, emptyObject), answer("end_turn", block{text: "Two."}),
		answer("end_turn"), answer("max_tokens"), answer("end_turn", block{text: "Fine."}))
	cutShort := map[string]any{"incomplete_details": map[string]any{"reason": "max_output_tokens"}}
	current.openAI.answers = []func(w http.ResponseWriter){
		openAIAnswer("completed", nil, listConnections, emptyObject), openAIAnswer("completed", nil, block{text: "Two."}),
		openAIAnswer("completed", nil), openAIAnswer("incomplete", cutShort), openAIAnswer("completed", nil, block{text: "Fine."}),
	}
	for providerID, model := range map[string]string{"anthropic": defaultClaudeModel, "openai": "gpt-6.3-astra"} {
		events := current.askModel(t, "", "which connections?", providerID, model)
		conversationID := events[0].ConversationID
		for _, event := range events {
			if event.Type == "toolResult" && event.Error != "" {
				t.Errorf("%s: %+v", providerID, event)
			}
		}
		for _, wanted := range []string{errEmptyAnswer.Error(), errAnswerTooLong.Error()} {
			events = current.askModel(t, conversationID, "unanswered", providerID, model)
			if last := events[len(events)-1]; last.Type != "error" || last.Message != wanted {
				t.Errorf("%s: %+v, want %q", providerID, last, wanted)
			}
		}
		if events = current.askModel(t, conversationID, "again", providerID, model); events[len(events)-1].Type != "done" {
			t.Errorf("%s: %+v", providerID, events)
		}
	}
	for name, lastRequest := range map[string]string{"Claude": string(current.claude.requests[4]["messages"]), "OpenAI": string(current.openAI.requests[4]["input"])} {
		if strings.Contains(lastRequest, "unanswered") || strings.Count(lastRequest, "aichat-test-orders") != 2 {
			t.Errorf("%s: %s", name, lastRequest)
		}
	}
}
