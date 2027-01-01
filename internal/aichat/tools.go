package aichat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolsIdle is how long dbpad-mcp keeps running after the last answer: it holds memory and database connections.
const toolsIdle = 5 * time.Minute

// toolSession is the connection to one dbpad-mcp, started with a question and ended when none has run for idleLife.
type toolSession struct {
	connect  func() (mcp.Transport, error)
	idleLife time.Duration

	mutex     sync.Mutex
	current   *mcp.ClientSession
	users     int // turns that are using it
	idleTimer *time.Timer
	closed    bool
}

// use returns the session, started if needed; it stays open at least until release is called.
func (tools *toolSession) use(ctx context.Context) (session *mcp.ClientSession, release func(), err error) {
	tools.mutex.Lock()
	defer tools.mutex.Unlock()
	session, err = tools.open(ctx)
	if err != nil {
		return nil, nil, err
	}
	tools.users++
	if tools.idleTimer != nil {
		tools.idleTimer.Stop()
	}
	return session, func() {
		tools.mutex.Lock()
		defer tools.mutex.Unlock()
		tools.users--
		if tools.users == 0 && !tools.closed {
			tools.idleTimer = time.AfterFunc(tools.idleLife, tools.closeIdle)
		}
	}, nil
}

func (tools *toolSession) closeIdle() {
	tools.mutex.Lock()
	var idleSession *mcp.ClientSession
	if tools.users == 0 { // a question may have come just as the timer ran out
		idleSession, tools.current = tools.current, nil
	}
	tools.mutex.Unlock()
	if idleSession != nil {
		_ = idleSession.Close()
	}
}

// open is called with the mutex held.
func (tools *toolSession) open(ctx context.Context) (*mcp.ClientSession, error) {
	if tools.closed {
		return nil, errors.New("dbpad is closing")
	}
	if tools.current != nil {
		return tools.current, nil
	}
	transport, err := tools.connect()
	if err != nil {
		return nil, err
	}
	startCtx, cancelStart := context.WithTimeout(ctx, 20*time.Second)
	defer cancelStart()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "dbpad-chat", Version: "1"}, nil).Connect(startCtx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("start dbpad-mcp: %w", err)
	}
	tools.current = session
	go func() {
		_ = session.Wait()
		tools.mutex.Lock()
		defer tools.mutex.Unlock()
		if tools.current == session {
			tools.current = nil
		}
	}()
	return session, nil
}

func (tools *toolSession) close() {
	tools.mutex.Lock()
	session := tools.current
	tools.current, tools.closed = nil, true
	if tools.idleTimer != nil {
		tools.idleTimer.Stop()
	}
	tools.mutex.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

// toolDefinition is a tool of dbpad-mcp as it is described to a model.
type toolDefinition struct {
	name        string
	description string
	schema      toolSchema
}

type toolSchema struct {
	Type                 string         `json:"type"`
	Properties           map[string]any `json:"properties"`
	Required             []string       `json:"required,omitempty"`
	AdditionalProperties any            `json:"additionalProperties,omitempty"`
}

func listTools(ctx context.Context, session *mcp.ClientSession) ([]toolDefinition, error) {
	var definitions []toolDefinition
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		encodedSchema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, err
		}
		definition := toolDefinition{name: tool.Name, description: tool.Description}
		if err := json.Unmarshal(encodedSchema, &definition.schema); err != nil {
			return nil, fmt.Errorf("%s: %w", tool.Name, err)
		}
		definition.schema.Type = "object"
		if definition.schema.Properties == nil {
			definition.schema.Properties = map[string]any{}
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

type toolOutcome struct {
	text     string
	failed   bool
	duration time.Duration
}

func callTool(ctx context.Context, session *mcp.ClientSession, name string, arguments json.RawMessage) toolOutcome {
	startedAt := time.Now()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	outcome := toolOutcome{duration: time.Since(startedAt)}
	if err != nil {
		outcome.text, outcome.failed = "the tool did not answer: "+err.Error(), true
		return outcome
	}
	var texts []string
	for _, content := range result.Content {
		if text, isText := content.(*mcp.TextContent); isText {
			texts = append(texts, text.Text)
		}
	}
	outcome.text, outcome.failed = strings.Join(texts, "\n"), result.IsError
	if outcome.text == "" {
		outcome.text = "(no output)"
	}
	return outcome
}

// event is what the panel shows of the outcome; the rows themselves go to Claude only.
func (outcome toolOutcome) event(callID string) Event {
	event := Event{Type: "toolResult", ID: callID, DurationMs: outcome.duration.Milliseconds()}
	if outcome.failed {
		event.Error = outcome.text
		return event
	}
	var shown struct {
		Rows       []json.RawMessage `json:"rows"`
		Incomplete string            `json:"incomplete"`
	}
	if json.Unmarshal([]byte(outcome.text), &shown) == nil {
		event.Rows, event.Incomplete = len(shown.Rows), shown.Incomplete
	}
	return event
}

// describeCall is what the panel shows while a tool runs.
func (service *Service) describeCall(callID string, name string, arguments json.RawMessage) Event {
	var input struct {
		Connection string `json:"connection"`
		Database   string `json:"database"`
		Schema     string `json:"schema"`
		Table      string `json:"table"`
		Search     string `json:"search"`
		SQL        string `json:"sql"`
		Folder     string `json:"folder"`
		Path       string `json:"path"`
		Key        string `json:"key"`
		Match      string `json:"match"`
	}
	_ = json.Unmarshal(arguments, &input) // dbpad-mcp checks the input; this is for display
	event := Event{Type: "tool", ID: callID, Name: name, Connection: input.Connection, Database: input.Database, SQL: input.SQL,
		Detail: cmp.Or(input.Search, input.Path, input.Folder, input.Key, input.Match)}
	if input.Table != "" {
		event.Detail = strings.TrimPrefix(input.Schema+"."+input.Table, ".")
	} else if input.Schema != "" {
		event.Detail = strings.TrimSpace(input.Schema + " " + input.Search)
	}
	profileList := service.config.ListProfiles()
	for _, profile := range profileList {
		if profile.ID == input.Connection {
			event.Connection, event.Production = profile.Name, profile.Prod
			return event
		}
	}
	for _, profile := range profileList {
		if input.Connection != "" && strings.EqualFold(profile.Name, input.Connection) {
			event.Connection = profile.Name
			event.Production = event.Production || profile.Prod
		}
	}
	return event
}
