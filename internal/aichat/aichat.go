// Package aichat is the chat with an AI model in the app. It sends the user's questions to Anthropic or OpenAI with the
// user's own key, or to the Claude Code program the user installed, and lets the model use the tools of dbpad-mcp, the same program other AI tools start: what may be read, and how much,
// is decided there and nowhere else. Chats are saved in dbpad's local store until the user deletes them.
package aichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	anthropicoption "github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	openaioption "github.com/openai/openai-go/v3/option"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

const (
	maxAnswerTokens = 32_000
	// maxToolRounds is how often a model may look something up before it has to answer.
	maxToolRounds = 25
	// maxContextTokens ends a chat: every question sends the whole chat again.
	maxContextTokens = 300_000
	maxTitleLength   = 60
)

var (
	ErrNoKey   = errors.New("add an API key first")
	ErrBusy    = errors.New("the chat is still answering")
	ErrTooLong = errors.New("this chat has become too long for this model; start a new one")
	errStopped = errors.New("stopped")
)

const systemPrompt = `You answer questions about the user's databases, Redis keys and S3 files inside dbpad, a database client, using its read-only tools.
Work out the answer yourself: look up connections, tables, columns, keys and files instead of guessing names, then query.
You can use several connections for one question. One statement runs on one connection, so query each and combine the results yourself.
Say which connection each figure comes from. If a question could mean more than one connection, such as development and production, use the one the user has open or ask; never present figures from one as the other.
If a tool fails, correct the statement or say what went wrong. Say so when a result is incomplete or you had to assume something.
You cannot change data. When the user wants a change, write the SQL, or the Redis command, in a code block for them to review and run.
Keep answers short: the answer first, then what it rests on. Use Markdown, put SQL in sql code blocks, and never use images.`

// Event is one line of a streamed answer.
type Event struct {
	Type           string `json:"type"`
	ConversationID string `json:"conversationId,omitempty"`
	Title          string `json:"title,omitempty"`
	Text           string `json:"text,omitempty"`

	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Connection string `json:"connection,omitempty"`
	Production bool   `json:"production,omitempty"`
	Database   string `json:"database,omitempty"`
	SQL        string `json:"sql,omitempty"`
	Detail     string `json:"detail,omitempty"`

	Error      string `json:"error,omitempty"`
	Rows       int    `json:"rows"`
	Incomplete string `json:"incomplete,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`

	Notice        string `json:"notice,omitempty"`
	ContextTokens int64  `json:"contextTokens,omitempty"`
	Message       string `json:"message,omitempty"`
	Stopped       bool   `json:"stopped,omitempty"`
}

// Question is what the user sends.
type Question struct {
	// ConversationID is "" for a new chat.
	ConversationID string
	Text           string
	// Provider and Model are used from now on; both "" = the chat's own.
	Provider string
	Model    string
	// OpenConnection and OpenDatabase are what the user has open; "" = nothing.
	OpenConnection string
	OpenDatabase   string
	Mentions       []Mention
}

// Mention is a #name in the question. A name typed only in part stands for every table it matches.
type Mention struct {
	Text   string           `json:"text"`
	Tables []MentionedTable `json:"tables"`
	// More says that there are more matches than Tables holds.
	More bool `json:"more,omitempty"`
}

// MentionedTable is a table a Mention may stand for.
type MentionedTable struct {
	Connection   string `json:"connection"`
	ConnectionID string `json:"connectionId"`
	Database     string `json:"database,omitempty"`
	Schema       string `json:"schema,omitempty"`
	Name         string `json:"name"`
}

// KeyStore keeps the API keys (the keychain).
type KeyStore interface {
	core.SecretStore
	SetPassword(secretID string, password string) error
	DeletePassword(secretID string) error
}

// Config wires a Service.
type Config struct {
	Passwords KeyStore
	Chats     *store.Store
	// Connect returns the transport to a new dbpad-mcp.
	Connect func() (mcp.Transport, error)
	// ListProfiles is used to show which connection a tool call is for.
	ListProfiles func() []core.Profile
	// ClaudeOptions and OpenAIOptions are added to the API clients (tests).
	ClaudeOptions []anthropicoption.RequestOption
	OpenAIOptions []openaioption.RequestOption
	// ClaudeCode is nil when the chat cannot use it.
	ClaudeCode *ClaudeCodeConfig
}

// Service runs the chats; several can answer at the same time.
type Service struct {
	config    Config
	tools     toolSession
	providers []*registeredProvider

	mutex sync.Mutex
	// running has the chats that are answering, by ID.
	running map[string]context.CancelCauseFunc
}

// New returns the service.
func New(config Config) *Service {
	service := &Service{config: config, tools: toolSession{connect: config.Connect, idleLife: toolsIdle}, running: map[string]context.CancelCauseFunc{},
		providers: []*registeredProvider{
			{id: claudeProviderID, name: "Anthropic", defaultModel: "claude-opus-5-6", provider: claude{config.ClaudeOptions}},
			{id: openAIProviderID, name: "OpenAI", defaultModel: "gpt-6.3-astra", provider: openAI{config.OpenAIOptions}},
		}}
	if config.ClaudeCode != nil {
		// first: the order is the one shown, and the first that is set up answers the first chat
		service.providers = slices.Insert(service.providers, 0, &registeredProvider{id: claudeCodeProviderID, name: "Claude Code",
			defaultModel: claudeCodeAccountModel, provider: claudeCode{*config.ClaudeCode}})
	}
	return service
}

// Close stops every answer and the tools program.
func (service *Service) Close() {
	service.mutex.Lock()
	for _, stop := range service.running {
		stop(errStopped)
	}
	service.mutex.Unlock()
	service.tools.close()
}

// Stop ends the running answer of a chat.
func (service *Service) Stop(chatID string) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if stop, isRunning := service.running[chatID]; isRunning {
		stop(errStopped)
	}
}

// IsRunning reports whether a chat is answering.
func (service *Service) IsRunning(chatID string) bool {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	_, isRunning := service.running[chatID]
	return isRunning
}

// List returns the saved chats and those answering their first question, the last used first.
func (service *Service) List(ctx context.Context) ([]store.Chat, error) {
	return service.config.Chats.ListChats(ctx, service.IsRunning)
}

// Get returns a chat with its turns.
func (service *Service) Get(ctx context.Context, chatID string) (store.Chat, []store.ChatTurn, error) {
	return service.config.Chats.ChatWithTurns(ctx, chatID)
}

// Update renames a chat, or changes its provider and model; "" leaves either as it is.
func (service *Service) Update(ctx context.Context, chatID string, title string, providerID string, model string) error {
	if providerID != "" {
		if _, err := service.providerByID(providerID); err != nil {
			return err
		}
	}
	return service.config.Chats.UpdateChat(ctx, chatID, titleOf(title), providerID, model)
}

// Delete stops a chat and removes it.
func (service *Service) Delete(ctx context.Context, chatID string) error {
	service.Stop(chatID)
	return service.config.Chats.DeleteChat(ctx, chatID)
}

// claim marks the chat as answering.
func (service *Service) claim(ctx context.Context, chatID string) (context.Context, context.CancelCauseFunc, error) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if _, isRunning := service.running[chatID]; isRunning {
		return nil, nil, ErrBusy
	}
	turnCtx, stop := context.WithCancelCause(ctx)
	service.running[chatID] = stop
	return turnCtx, stop, nil
}

func (service *Service) release(chatID string) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	delete(service.running, chatID)
}

// openChat loads the chat with the provider and model of the question. A new one is named after its first question and
// not saved yet.
func (service *Service) openChat(ctx context.Context, question Question) (store.Chat, []store.ChatTurn, error) {
	if question.ConversationID != "" {
		chat, turns, err := service.config.Chats.ChatWithTurns(ctx, question.ConversationID)
		if err == nil && question.Model != "" {
			chat.Provider, chat.Model = question.Provider, question.Model
		}
		return chat, turns, err
	}
	chat := store.Chat{ID: uuid.NewString(), Title: titleOf(question.Text), Provider: question.Provider, Model: question.Model, UpdatedAt: time.Now()}
	if chat.Model == "" {
		var err error
		if _, chat.Provider, chat.Model, err = service.Providers(); err != nil {
			return store.Chat{}, nil, err
		}
	}
	return chat, nil, nil
}

// titleOf is the first line of a question, shortened.
func titleOf(text string) string {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	characters := []rune(strings.TrimSpace(firstLine))
	if len(characters) > maxTitleLength {
		return strings.TrimSpace(string(characters[:maxTitleLength])) + "…"
	}
	return string(characters)
}

// Ask answers a question and sends the answer to emit as it comes. An error is returned only when nothing was sent yet;
// later ones are sent as an event. A turn that fails or is stopped is not kept in the chat.
func (service *Service) Ask(ctx context.Context, question Question, emit func(Event) error) error {
	if service.IsRunning(question.ConversationID) {
		return ErrBusy
	}
	chat, turns, err := service.openChat(ctx, question)
	if err != nil {
		return err
	}
	chosenProvider, err := service.providerByID(chat.Provider)
	if err != nil {
		return err
	}
	apiKey, err := service.apiKey(chosenProvider)
	if err != nil {
		return err
	}
	if apiKey == "" {
		return fmt.Errorf("%w for %s", ErrNoKey, chosenProvider.name)
	}
	turnCtx, stop, err := service.claim(ctx, chat.ID)
	if err != nil {
		return err
	}
	defer stop(nil)
	// only once: a next question may already hold the chat when this function returns
	releaseChat := sync.OnceFunc(func() { service.release(chat.ID) })
	defer releaseChat()
	if question.ConversationID == "" {
		err = service.config.Chats.CreateChat(ctx, chat)
	} else if question.Model != "" {
		err = service.config.Chats.UpdateChat(ctx, chat.ID, "", chat.Provider, chat.Model)
	}
	if err != nil {
		return err
	}
	turn := &turnRun{service: service, ctx: turnCtx, emitEvent: emit, stop: stop, provider: chosenProvider, apiKey: apiKey, chat: chat, history: turns,
		contextTokens: chat.ContextTokens, question: []string{contextHint(question, time.Now()), question.Text}}
	turn.emit(Event{Type: "started", ConversationID: chat.ID, Title: chat.Title})
	notice, err := turn.run()
	finalEvent := Event{Type: "done", Notice: notice, ContextTokens: turn.contextTokens}
	if err == nil {
		err = service.saveTurn(question.Text, turn, finalEvent)
	}
	if err != nil {
		finalEvent = Event{Type: "error", Message: "Stopped.", Stopped: true}
		if !errors.Is(context.Cause(turnCtx), errStopped) {
			finalEvent = Event{Type: "error", Message: chosenProvider.describeError(err).Error()}
		}
	}
	// the chat can take the next question as soon as the reader sees the end
	releaseChat()
	_ = emit(finalEvent)
	return nil
}

func (service *Service) saveTurn(questionText string, turn *turnRun, finalEvent Event) error {
	messages, err := turn.exchange.newMessages()
	if err != nil {
		return err
	}
	events, err := json.Marshal(append(turn.shownEvents, finalEvent))
	if err != nil {
		return err
	}
	savedTurn := store.ChatTurn{Question: questionText, Provider: turn.provider.id, Messages: messages, Events: events}
	if err := service.config.Chats.AddChatTurn(context.Background(), turn.chat.ID, savedTurn, turn.contextTokens, time.Now()); err != nil {
		return fmt.Errorf("save the answer: %w", err)
	}
	return nil
}

// contextHint carries what changes from question to question, so that the instructions before it stay the same and cached.
func contextHint(question Question, now time.Time) string {
	hint := "Today is " + now.Format("Monday, 2 January 2006") + "."
	if question.OpenConnection != "" {
		openConnection, _ := json.Marshal(question.OpenConnection)
		hint += fmt.Sprintf(" Open in dbpad: connection %s", openConnection)
		if question.OpenDatabase != "" {
			openDatabase, _ := json.Marshal(question.OpenDatabase)
			hint += fmt.Sprintf(", database %s", openDatabase)
		}
		hint += "."
	}
	if len(question.Mentions) > 0 {
		mentions, _ := json.Marshal(question.Mentions) // it escapes < and >, so a name cannot end the block
		hint += " Tables named with # in the question: " + string(mentions) + ". Describe them directly instead of listing tables." +
			" When one text has several tables, or \"more\", it is part of a name: use the table that fits the question and say which, or ask." +
			" When it has none, look it up with the tools: it may be a table, a Redis key or an S3 file."
	}
	return "<context>" + hint + "</context>"
}
