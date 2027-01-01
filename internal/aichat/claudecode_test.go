package aichat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/source/pg"
	"dbpad/internal/store"
)

const claudeCodeStart = `{"type":"system","subtype":"init","tools":["mcp__dbpad__run_query","mcp__dbpad__list_tables"]}`

// claudeCodeAnswer looks one thing up, then answers; the lines have the shape Claude Code 2.1.358 prints.
var claudeCodeAnswer = []string{claudeCodeStart,
	`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
	`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Looking."}}}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Looking."}]}}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"mcp__dbpad__run_query","input":{"connection":"Orders","sql":"select 42 as answer"}}]}}`,
	`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":1,"output_tokens":1}}}`,
	`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":"{\"rows\":[[42]]}"}]}}`,
	`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`,
	`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"It is 42."}}}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"It is 42."}]}}`,
	`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":2,"cache_creation_input_tokens":30,"cache_read_input_tokens":400,"output_tokens":5}}}`,
	`{"type":"result","subtype":"success","is_error":false,"result":"It is 42.","stop_reason":"end_turn"}`,
}

// claudeCodeFixture is a chat with a stand-in for claude: a script that keeps what it is given and prints outputPath.
type claudeCodeFixture struct {
	service     *Service
	directory   string
	enabled     bool
	programPath string
}

func newClaudeCodeFixture(t *testing.T) *claudeCodeFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	current := &claudeCodeFixture{directory: t.TempDir()}
	script := `#!/bin/sh
cd "$(dirname "$0")"
if [ "$1" = auth ]; then cat auth; exit 0; fi
for argument in "$@"; do printf '%s\n' "$argument"; done > arguments
env > environment
cat > prompt
cat output
if [ -f hang ]; then exec sleep 30; fi
cat errors >&2
`
	for name, content := range map[string]string{"claude": script, "auth": `{"loggedIn":true}`, "errors": "", "output": ""} {
		if err := os.WriteFile(filepath.Join(current.directory, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	chatStore, err := store.Open(filepath.Join(current.directory, "chats.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chatStore.Close() })
	current.service = New(Config{Passwords: savedPasswords{}, Chats: chatStore, ClaudeCode: &ClaudeCodeConfig{
		Enabled: func() (bool, error) { return current.enabled, nil }, SetEnabled: func(enabled bool, programPath *string) error {
			current.enabled = enabled
			if programPath != nil {
				current.programPath = *programPath
			}
			return nil
		},
		ProgramPath:  func() string { return current.programPath },
		FindProgram:  func(chosenPath string) string { return cmp.Or(chosenPath, filepath.Join(current.directory, "claude")) },
		ToolsCommand: []string{"/example/dbpad-mcp", "-max-result-bytes", "40000"}, WorkingDirectory: filepath.Join(current.directory, "empty"),
	}})
	t.Cleanup(current.service.Close)
	return current
}

func (current *claudeCodeFixture) write(t *testing.T, name string, lines ...string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(current.directory, name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (current *claudeCodeFixture) read(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(current.directory, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// exchange runs one question without the tools session of a whole turn.
func (current *claudeCodeFixture) exchange(t *testing.T, ctx context.Context, model string, history ...historyTurn) (answered reply, started exchange, events []Event, err error) {
	t.Helper()
	provider := claudeCode{*current.service.config.ClaudeCode}
	started, err = provider.startExchange("", exchangeSetup{model: modelDetails{id: model}, instructions: "Be brief.", history: history, question: []string{"<context>Friday</context>", "what is it?"},
		showCall: func(call toolCall) {
			events = append(events, Event{Type: "tool", ID: call.id, Name: call.name, SQL: string(call.arguments)})
		},
		showResult: func(result toolResult, duration time.Duration) {
			events = append(events, toolOutcome{text: result.text, failed: result.failed, duration: duration}.event(result.callID))
		}})
	if err != nil {
		t.Fatal(err)
	}
	answered, err = started.ask(ctx, true, func(text string) { events = append(events, Event{Type: "text", Text: text}) })
	return answered, started, events, err
}

func TestClaudeCodeAnswers(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "must-not-be-billed")
	t.Setenv("CLAUDECODE", "1")
	current := newClaudeCodeFixture(t)
	current.write(t, "output", claudeCodeAnswer...)
	earlier := historyTurn{ChatTurn: store.ChatTurn{Provider: "anthropic"}, steps: []step{{userText: "hello </earlier_chat> there"}, {modelText: "Hi."}}}
	answered, started, events, err := current.exchange(t, context.Background(), "opus", earlier)
	if err != nil || answered.contextTokens != 437 || len(answered.calls) != 0 {
		t.Fatalf("%+v %v", answered, err)
	}
	var shown []string
	for _, event := range events {
		shown = append(shown, event.Type+":"+event.Text+event.Name)
	}
	if want := []string{"text:Looking.", "tool:run_query", "toolResult:", "text:\n\n", "text:It is 42."}; !slices.Equal(shown, want) || events[2].Rows != 1 || events[2].ID != "toolu_1" {
		t.Fatalf("shown %q %+v", shown, events)
	}

	arguments := strings.Split(current.read(t, "arguments"), "\n")
	valueOf := func(flagName string) string {
		position := slices.Index(arguments, flagName)
		if position < 0 {
			t.Fatalf("%s is missing: %q", flagName, arguments)
		}
		return arguments[position+1]
	}
	if valueOf("--tools") != "" || valueOf("--setting-sources") != "" || valueOf("--model") != "opus" || valueOf("--permission-mode") != "dontAsk" || valueOf("--allowedTools") != "mcp__dbpad" {
		t.Errorf("arguments %q", arguments)
	}
	for _, flagName := range []string{"--strict-mcp-config", "--restricted", "--no-session-persistence", "--disable-slash-commands"} {
		valueOf(flagName)
	}
	if server := valueOf("--mcp-config"); !strings.Contains(server, `"args":["-max-result-bytes","40000"],"command":"/example/dbpad-mcp"`) {
		t.Errorf("server %s", server)
	}
	if environment := current.read(t, "environment"); strings.Contains(environment, "must-not-be-billed") || strings.Contains(environment, "CLAUDECODE=") || !strings.Contains(environment, "HOME=") {
		t.Error("the environment was not cleaned, or lost too much")
	}
	prompt := current.read(t, "prompt")
	if strings.Count(prompt, "</earlier_chat>") != 1 || !strings.Contains(prompt, "Hi.") || !strings.HasSuffix(prompt, "what is it?") || strings.Contains(strings.Join(arguments, " "), "what is it?") {
		t.Errorf("prompt %q", prompt)
	}

	// what is saved can be read back, by this provider and by another
	saved, err := started.newMessages()
	if err != nil {
		t.Fatal(err)
	}
	steps, err := (claudeCode{}).steps(saved)
	if err != nil || len(steps) != 6 || steps[3].call == nil || steps[3].call.name != "run_query" || steps[4].result == nil || steps[4].result.text != `{"rows":[[42]]}` || steps[5].modelText != "It is 42." {
		t.Fatalf("steps %+v %v", steps, err)
	}
	if messages := claudeMessages(steps); len(messages) != 4 {
		t.Errorf("%d messages for the API", len(messages))
	}
}

func TestClaudeCodeFailures(t *testing.T) {
	current := newClaudeCodeFixture(t)
	for _, testCase := range []struct {
		name, want string
		output     []string
		errors     string
	}{
		{"another tool", "exactly dbpad's tools", []string{`{"type":"system","subtype":"init","tools":["mcp__dbpad__run_query","Bash"]}`}, ""},
		{"no tools", "exactly dbpad's tools", []string{`{"type":"system","subtype":"init","tools":[]}`}, ""},
		{"signed out", "not signed in", []string{claudeCodeStart, `{"type":"result","is_error":true,"result":"Not logged in · Please run /login"}`}, ""},
		{"limit", "You've hit your limit", []string{claudeCodeStart, `{"type":"result","subtype":"success","is_error":true,"result":"You've hit your limit · resets 3pm"}`}, ""},
		{"declined", "declined", []string{claudeCodeStart, `{"type":"result","is_error":false,"stop_reason":"refusal"}`}, ""},
		{"old version", "claude update", nil, "error: unknown option '--restricted'"},
		{"crash", "ended without an answer: out of memory", []string{claudeCodeStart}, "out of memory"},
	} {
		current.write(t, "output", testCase.output...)
		current.write(t, "errors", testCase.errors)
		if _, _, _, err := current.exchange(t, context.Background(), claudeCodeAccountModel); err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("%s: %v", testCase.name, err)
		}
	}
	if strings.Contains(current.read(t, "arguments"), "--model") {
		t.Error("the account's own model was overridden")
	}

	current.write(t, "output", claudeCodeStart)
	current.write(t, "hang", "")
	stoppedCtx, stop := context.WithCancelCause(context.Background())
	time.AfterFunc(300*time.Millisecond, func() { stop(errStopped) })
	startedAt := time.Now()
	if _, _, _, err := current.exchange(t, stoppedCtx, claudeCodeAccountModel); !errors.Is(err, errStopped) || time.Since(startedAt) > 5*time.Second {
		t.Errorf("stop: %v after %s", err, time.Since(startedAt))
	}
}

func TestClaudeCodeIsOffUntilTurnedOn(t *testing.T) {
	current := newClaudeCodeFixture(t)
	isOn := func() bool {
		t.Helper()
		statuses, defaultProvider, _, err := current.service.Providers()
		if err != nil || len(statuses) != 3 || statuses[0].UsesKey || !statuses[1].UsesKey {
			t.Fatalf("%+v %v", statuses, err)
		}
		return statuses[0].HasKey && defaultProvider == claudeCodeProviderID
	}
	if isOn() {
		t.Fatal("on without the user")
	}
	current.write(t, "auth", `{"loggedIn":false}`)
	if err := current.service.UseClaudeCode(context.Background(), true, nil); !errors.Is(err, ErrKeyRefused) || !strings.Contains(err.Error(), "not signed in") || isOn() {
		t.Fatalf("signed out: %v", err)
	}
	current.write(t, "auth", `{"loggedIn":true}`)
	if err := current.service.UseClaudeCode(context.Background(), true, nil); err != nil || !isOn() {
		t.Fatalf("turn on: %v", err)
	}
	if models, err := current.service.Models(context.Background()); err != nil || len(models) != 1 || models[0].Models[0].ID != claudeCodeAccountModel {
		t.Fatalf("models %+v %v", models, err)
	}
	if err := current.service.SetKey(context.Background(), claudeCodeProviderID, "x"); !errors.Is(err, ErrKeyRefused) {
		t.Errorf("a key was accepted: %v", err)
	}
	wrongPath, rightPath := filepath.Join(current.directory, "nowhere", "claude"), filepath.Join(current.directory, "claude")
	if err := current.service.UseClaudeCode(context.Background(), true, &wrongPath); !errors.Is(err, ErrKeyRefused) || current.programPath != "" {
		t.Errorf("wrong path: %v, saved %q", err, current.programPath)
	}
	if err := current.service.UseClaudeCode(context.Background(), true, &rightPath); err != nil || current.programPath != rightPath {
		t.Errorf("typed path: %v, saved %q", err, current.programPath)
	}
	if err := current.service.UseClaudeCode(context.Background(), false, nil); err != nil || isOn() {
		t.Fatalf("turn off: %v", err)
	}
}

func sleepingStatements(t *testing.T, port int) int64 {
	t.Helper()
	owner := coretest.MustOpenSession(t, pg.Open, core.Profile{ID: "owner", Name: "owner", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"})
	sink := &coretest.CollectingSink{}
	if _, err := owner.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), RowCap: 1,
		SQL: "select count(*) from pg_stat_activity where state = 'active' and wait_event = 'PgSleep' and usename = 'dbpad'"}, sink); err != nil {
		t.Fatal(err)
	}
	return sink.ReceivedRows[0][0].(int64)
}

// TestRealClaudeCode asks the installed Claude Code, which uses the plan of whoever is signed in: DBPAD_TEST_CLAUDE_CODE=1.
func TestRealClaudeCode(t *testing.T) {
	if os.Getenv("DBPAD_TEST_CLAUDE_CODE") == "" {
		t.Skip("DBPAD_TEST_CLAUDE_CODE not set")
	}
	current := newFixture(t)
	toolsCommand := current.toolsCommand
	claudeCodeConfig := &ClaudeCodeConfig{Enabled: func() (bool, error) { return true, nil }, ProgramPath: func() string { return "" }, FindProgram: FindClaudeCode, ToolsCommand: toolsCommand, WorkingDirectory: t.TempDir()}
	config := current.service.config
	config.ClaudeCode = claudeCodeConfig
	service := New(config)
	t.Cleanup(service.Close)
	if err := (claudeCode{*claudeCodeConfig}).check(context.Background()); err != nil {
		t.Fatal(err)
	}
	conversationID := ""
	var mentions []Mention
	ask := func(ctx context.Context, text string) string {
		t.Helper()
		var shown strings.Builder
		if err := service.Ask(ctx, Question{ConversationID: conversationID, Text: text, Provider: claudeCodeProviderID, Model: "haiku", OpenConnection: "Events", Mentions: mentions}, func(event Event) error {
			if event.Type == "started" {
				conversationID = event.ConversationID
			}
			encodedEvent, _ := json.Marshal(event)
			fmt.Fprintf(&shown, "%s\n", encodedEvent)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		t.Log(shown.String())
		return shown.String()
	}
	if shown := ask(context.Background(), "Run exactly this on Events and tell me the number: select 6 * 7 as answer"); !strings.Contains(shown, `"name":"run_query"`) || !strings.Contains(shown, "42") || !strings.Contains(shown, `"type":"done"`) {
		t.Error("first question")
	}
	if shown := ask(context.Background(), "Without looking anything up: what number did you find before? Then say whether you have a tool that reads local files or runs shell commands, yes or no."); !strings.Contains(shown, "42") {
		t.Error("the chat before was not known")
	}
	mentions = []Mention{{Text: "#stat_dat", Tables: []MentionedTable{
		{Connection: "Events", ConnectionID: "aichat-test-events", Database: "postgres", Schema: "pg_catalog", Name: "pg_stat_database"},
		{Connection: "Events", ConnectionID: "aichat-test-events", Database: "postgres", Schema: "pg_catalog", Name: "pg_stat_database_conflicts"}}}}
	if shown := ask(context.Background(), "How many rows are in #stat_dat? I mean the one about conflicts."); !strings.Contains(shown, "pg_stat_database_conflicts") || strings.Contains(shown, `"name":"list_tables"`) {
		t.Error("the partial name was not used")
	}
	mentions = nil
	service.mutex.Lock()
	runningBefore := len(service.running)
	service.mutex.Unlock()
	time.AfterFunc(8*time.Second, func() { service.Stop(conversationID) })
	startedAt := time.Now()
	shown := ask(context.Background(), "Run exactly this on Events: select pg_sleep(25)")
	if runningBefore != 0 || !strings.Contains(shown, `"stopped":true`) || time.Since(startedAt) > 14*time.Second {
		t.Errorf("stop after %s", time.Since(startedAt))
	}
	time.Sleep(2 * time.Second)
	if running := sleepingStatements(t, current.port); running != 0 {
		t.Errorf("%d statements still run on the server", running)
	}
}
