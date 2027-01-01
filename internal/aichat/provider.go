package aichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"dbpad/internal/store"
)

// provider is a company whose models can answer. It only talks to its API: the tool calls, limits and saving are the same
// for all of them.
type provider interface {
	listModels(ctx context.Context, apiKey string) ([]modelDetails, error)
	// startExchange prepares a question; nothing is sent yet.
	startExchange(apiKey string, setup exchangeSetup) (exchange, error)
	// steps reads what this provider saved, so that another one can continue the chat.
	steps(savedMessages json.RawMessage) ([]step, error)
	// describeError turns an API failure into something the user can act on.
	describeError(err error) error
}

// exchange is one question until its answer.
type exchange interface {
	// ask sends everything so far and passes the text on as it arrives.
	ask(ctx context.Context, allowTools bool, emitText func(text string)) (reply, error)
	addResults(results []toolResult)
	// newMessages is a JSON array of what this question added to the chat.
	newMessages() (json.RawMessage, error)
}

type exchangeSetup struct {
	chatID       string
	model        modelDetails
	instructions string
	tools        []toolDefinition
	history      []historyTurn
	// question is the context hint and the user's text.
	question []string
	// showCall and showResult show a tool call, for a provider that runs the tools itself.
	showCall   func(call toolCall)
	showResult func(result toolResult, duration time.Duration)
}

// reply is one answer of a model: final, or tool calls it waits for.
type reply struct {
	calls         []toolCall
	contextTokens int64
	notice        string
}

type toolCall struct {
	id        string
	name      string
	arguments json.RawMessage
}

type toolResult struct {
	callID string
	text   string
	failed bool
}

// step is a piece of a chat in no provider's format. Exactly one field is set.
type step struct {
	userText  string
	modelText string
	call      *toolCall
	result    *toolResult
}

// historyTurn is an earlier question; steps is set only when another provider answered it.
type historyTurn struct {
	store.ChatTurn
	steps []step
}

// readableHistory translates the turns that other providers than the given one answered.
func (service *Service) readableHistory(turns []store.ChatTurn, providerID string) ([]historyTurn, error) {
	history := make([]historyTurn, len(turns))
	for index, turn := range turns {
		history[index].ChatTurn = turn
		if turn.Provider == providerID {
			continue
		}
		author, err := service.providerByID(turn.Provider)
		if err != nil {
			return nil, err
		}
		if history[index].steps, err = author.steps(turn.Messages); err != nil {
			return nil, err
		}
	}
	return history, nil
}

type modelDetails struct {
	id          string
	displayName string
	// contextLimit is the size from which a chat is not continued.
	contextLimit int64
	// native is what the provider keeps about the model for itself.
	native any
}

// ModelChoice is a model the user can pick.
type ModelChoice struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

// ProviderModels are the models of one provider, or why they could not be read.
type ProviderModels struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Models []ModelChoice `json:"models"`
	Error  string        `json:"error"`
}

// ProviderStatus says whether the user saved a key for a provider.
type ProviderStatus struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// HasKey also says that the user turned on a provider that needs no key.
	HasKey bool `json:"hasKey"`
	// UsesKey is false for Claude Code, which has its own login.
	UsesKey bool `json:"usesKey"`
}

// registeredProvider is a provider with what dbpad keeps about it.
type registeredProvider struct {
	provider
	id           string
	name         string
	defaultModel string

	modelsMutex sync.Mutex
	// models is kept until dbpad quits or the key changes.
	models []modelDetails
}

// secretID is the keychain entry of the API key; a profile ID never contains a colon.
func (registered *registeredProvider) secretID() string { return "ai:" + registered.id + "-api-key" }

func (registered *registeredProvider) forgetModels() {
	registered.modelsMutex.Lock()
	defer registered.modelsMutex.Unlock()
	registered.models = nil
}

func (registered *registeredProvider) allModels(ctx context.Context, apiKey string) ([]modelDetails, error) {
	registered.modelsMutex.Lock()
	defer registered.modelsMutex.Unlock()
	if registered.models != nil {
		return registered.models, nil
	}
	fetchCtx, cancelFetch := context.WithTimeout(ctx, 20*time.Second)
	defer cancelFetch()
	models, err := registered.listModels(fetchCtx, apiKey)
	if err != nil {
		return nil, registered.describeError(err)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("%s lists no models for this API key", registered.name)
	}
	registered.models = models
	return models, nil
}

func (registered *registeredProvider) model(ctx context.Context, apiKey string, modelID string) (modelDetails, error) {
	models, err := registered.allModels(ctx, apiKey)
	if err != nil {
		return modelDetails{}, err
	}
	position := slices.IndexFunc(models, func(model modelDetails) bool { return model.id == modelID })
	if position < 0 {
		return modelDetails{}, fmt.Errorf("the model %s is not available to this API key; choose another one", modelID)
	}
	return models[position], nil
}

func (service *Service) providerByID(providerID string) (*registeredProvider, error) {
	for _, registered := range service.providers {
		if registered.id == providerID {
			return registered, nil
		}
	}
	return nil, fmt.Errorf("unknown provider: %s", providerID)
}

// apiKey returns "" for a provider the user has not set up. Claude Code has no key: turned on, it gets a stand-in.
func (service *Service) apiKey(registered *registeredProvider) (string, error) {
	if registered.id == claudeCodeProviderID {
		enabled, err := service.config.ClaudeCode.Enabled()
		if err != nil || !enabled {
			return "", err
		}
		return "no key needed", nil
	}
	apiKey, err := service.config.Passwords.Password(registered.secretID())
	if err != nil {
		return "", fmt.Errorf("read the %s API key: %w", registered.name, err)
	}
	return apiKey, nil
}

// Providers lists the providers and the provider and model of a first chat.
func (service *Service) Providers() (statuses []ProviderStatus, defaultProvider string, defaultModel string, err error) {
	for _, registered := range service.providers {
		apiKey, err := service.apiKey(registered)
		if err != nil {
			return nil, "", "", err
		}
		statuses = append(statuses, ProviderStatus{ID: registered.id, Name: registered.name, HasKey: apiKey != "", UsesKey: registered.id != claudeCodeProviderID})
		if apiKey != "" && defaultProvider == "" {
			defaultProvider, defaultModel = registered.id, registered.defaultModel
		}
	}
	if defaultProvider == "" {
		defaultProvider, defaultModel = service.providers[0].id, service.providers[0].defaultModel
	}
	return statuses, defaultProvider, defaultModel, nil
}

// Models lists the models of every provider with a key. One that cannot be read does not hide the others.
func (service *Service) Models(ctx context.Context) ([]ProviderModels, error) {
	lists := []ProviderModels{}
	var fetching sync.WaitGroup
	for _, registered := range service.providers {
		apiKey, err := service.apiKey(registered)
		if err != nil {
			return nil, err
		}
		if apiKey != "" {
			lists = append(lists, ProviderModels{ID: registered.id, Name: registered.name, Models: []ModelChoice{}})
		}
	}
	for index := range lists {
		fetching.Go(func() {
			list := &lists[index]
			registered, err := service.providerByID(list.ID)
			if err == nil {
				var apiKey string
				if apiKey, err = service.apiKey(registered); err == nil {
					var models []modelDetails
					models, err = registered.allModels(ctx, apiKey)
					for _, model := range models {
						list.Models = append(list.Models, ModelChoice{ID: model.id, DisplayName: model.displayName})
					}
				}
			}
			if err != nil {
				list.Error = err.Error()
			}
		})
	}
	fetching.Wait()
	return lists, nil
}

// ErrKeyRefused wraps why a key was not saved.
var ErrKeyRefused = errors.New("key not accepted")

// SetKey saves the key of a provider after trying it, which is free; "" removes it.
func (service *Service) SetKey(ctx context.Context, providerID string, apiKey string) error {
	registered, err := service.providerByID(providerID)
	if err != nil {
		return keyRefusal{err}
	}
	if registered.id == claudeCodeProviderID {
		return keyRefusal{errors.New("Claude Code has no API key")}
	}
	if apiKey == "" {
		registered.forgetModels()
		return service.config.Passwords.DeletePassword(registered.secretID())
	}
	checkCtx, cancelCheck := context.WithTimeout(ctx, 20*time.Second)
	defer cancelCheck()
	if _, err := registered.listModels(checkCtx, apiKey); err != nil {
		return keyRefusal{registered.describeError(err)}
	}
	if err := service.config.Passwords.SetPassword(registered.secretID(), apiKey); err != nil {
		return err
	}
	registered.forgetModels()
	return nil
}

// keyRefusal shows only the reason and is found with ErrKeyRefused.
type keyRefusal struct{ reason error }

func (refusal keyRefusal) Error() string        { return refusal.reason.Error() }
func (refusal keyRefusal) Is(target error) bool { return target == ErrKeyRefused }

// describeStatus explains an HTTP failure of a provider's API.
func describeStatus(providerName string, statusCode int, requestID string, message string) error {
	log.Printf("dbpad: %s API status %d, request %s", providerName, statusCode, requestID)
	switch statusCode {
	case 401:
		return fmt.Errorf("%s did not accept the API key", providerName)
	case 402:
		return fmt.Errorf("your %s account has a billing problem: %s", providerName, message)
	case 403, 404:
		return errors.New("this API key may not do that: " + message)
	case 413:
		return ErrTooLong
	case 429:
		return fmt.Errorf("your %s account has reached a limit: %s", providerName, message)
	case 500, 502, 503, 504, 529:
		return fmt.Errorf("%s is overloaded or has a problem; try again in a moment", providerName)
	}
	return fmt.Errorf("%s refused the request (%d): %s", providerName, statusCode, message)
}

func describeConnectionError(providerName string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New(providerName + " did not answer in time")
	}
	return err
}

// validArguments replaces arguments that are not a JSON object, such as none at all for a tool without inputs.
func validArguments(arguments string) json.RawMessage {
	var object map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(arguments)), &object) != nil || object == nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(arguments)
}
