package aichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
)

const (
	openAIProviderID = "openai"
	// openAIContextLimit is the same for all models: OpenAI's list does not say how much each one can read.
	openAIContextLimit = 250_000
)

// openAI answers with OpenAI's models, through the Responses API.
type openAI struct{ clientOptions []option.RequestOption }

// options leave out what openai.NewClient would take from OPENAI_* variables: a key or address from the environment must
// not replace what the user set here.
func (provider openAI) options(apiKey string) []option.RequestOption {
	return append([]option.RequestOption{option.WithEnvironmentProduction(), option.WithAPIKey(apiKey)}, provider.clientOptions...)
}

func (provider openAI) describeError(err error) error {
	var apiError *openai.Error
	if !errors.As(err, &apiError) {
		return describeConnectionError("OpenAI", err)
	}
	if apiError.Code == "context_length_exceeded" {
		return ErrTooLong
	}
	requestID := ""
	if apiError.Response != nil {
		requestID = apiError.Response.Header.Get("X-Request-Id")
	}
	return describeStatus("OpenAI", apiError.StatusCode, requestID, apiError.Message)
}

// OpenAI lists all its models without saying what they are for, so the names have to tell.
var (
	openAIChatModel  = regexp.MustCompile(`^gpt-([5-9]|[1-9]\d)`)
	openAIOtherModel = regexp.MustCompile(`audio|realtime|transcribe|tts|image|search|live`)
	openAIDatedModel = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
)

// listModels returns the newest first, without the dated copies of each model.
func (provider openAI) listModels(ctx context.Context, apiKey string) ([]modelDetails, error) {
	modelService := openai.NewModelService(provider.options(apiKey)...)
	var available []openai.Model
	pages := modelService.ListAutoPaging(ctx)
	for pages.Next() {
		model := pages.Current()
		if openAIChatModel.MatchString(model.ID) && !openAIOtherModel.MatchString(model.ID) && !openAIDatedModel.MatchString(model.ID) {
			available = append(available, model)
		}
	}
	if err := pages.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(available, func(left openai.Model, right openai.Model) int { return int(right.Created - left.Created) })
	models := make([]modelDetails, len(available))
	for index, model := range available {
		models[index] = modelDetails{id: model.ID, displayName: openAIDisplayName(model.ID), contextLimit: openAIContextLimit}
	}
	return models, nil
}

// openAIDisplayName turns gpt-5.4-mini into GPT-5.4 Mini.
func openAIDisplayName(modelID string) string {
	words := strings.Split(strings.TrimPrefix(modelID, "gpt-"), "-")
	for index, word := range words {
		if word != "" {
			words[index] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return "GPT-" + strings.Join(words, " ")
}

type openAIExchange struct {
	service responses.ResponseService
	request responses.ResponseNewParams
	// history and added are the items of earlier questions and of this one, as JSON.
	history []json.RawMessage
	added   []json.RawMessage
	// plainHistory is the history without the model's reasoning.
	plainHistory func() ([]json.RawMessage, error)
}

func (provider openAI) startExchange(apiKey string, setup exchangeSetup) (exchange, error) {
	current := &openAIExchange{service: responses.NewResponseService(provider.options(apiKey)...)}
	current.request = responses.ResponseNewParams{
		Model: setup.model.id, Instructions: openai.String(setup.instructions), MaxOutputTokens: openai.Int(maxAnswerTokens),
		// query results are in here: OpenAI must not keep the chat
		Store:          openai.Bool(false),
		PromptCacheKey: openai.String(setup.chatID),
	}
	for _, definition := range setup.tools {
		parameters := map[string]any{"type": definition.schema.Type, "properties": definition.schema.Properties}
		if len(definition.schema.Required) > 0 {
			parameters["required"] = definition.schema.Required
		}
		if definition.schema.AdditionalProperties != nil {
			parameters["additionalProperties"] = definition.schema.AdditionalProperties
		}
		// strict would make every optional input required
		tool := responses.ToolParamOfFunction(definition.name, parameters, false)
		tool.OfFunction.Description = openai.String(definition.description)
		current.request.Tools = append(current.request.Tools, tool)
	}
	for _, turn := range setup.history {
		if turn.Provider != openAIProviderID {
			translatedItems, err := openAIItems(turn.steps)
			if err != nil {
				return nil, err
			}
			current.history = append(current.history, translatedItems...)
			continue
		}
		var savedItems []json.RawMessage
		if err := json.Unmarshal(turn.Messages, &savedItems); err != nil {
			return nil, fmt.Errorf("read the saved chat: %w", err)
		}
		current.history = append(current.history, savedItems...)
	}
	current.plainHistory = func() ([]json.RawMessage, error) {
		var plainItems []json.RawMessage
		for _, turn := range setup.history {
			turnSteps := turn.steps
			if turn.Provider == openAIProviderID {
				var err error
				if turnSteps, err = provider.steps(turn.Messages); err != nil {
					return nil, err
				}
			}
			translatedItems, err := openAIItems(turnSteps)
			if err != nil {
				return nil, err
			}
			plainItems = append(plainItems, translatedItems...)
		}
		return plainItems, nil
	}
	var questionSteps []step
	for _, text := range setup.question {
		questionSteps = append(questionSteps, step{userText: text})
	}
	var err error
	current.added, err = openAIItems(questionSteps)
	return current, err
}

func (current *openAIExchange) newMessages() (json.RawMessage, error) {
	return json.Marshal(current.added)
}

func (current *openAIExchange) addResults(results []toolResult) {
	for index := range results {
		// a result of plain text always encodes
		items, _ := openAIItems([]step{{result: &results[index]}})
		current.added = append(current.added, items...)
	}
}

func (current *openAIExchange) ask(ctx context.Context, allowTools bool, emitText func(text string)) (reply, error) {
	answered, err := current.send(ctx, allowTools, emitText)
	var apiError *openai.Error
	if errors.As(err, &apiError) && apiError.Code == "invalid_encrypted_content" {
		// the reasoning belongs to another account, because the user changed the key: go on without it
		if current.history, err = current.plainHistory(); err != nil {
			return reply{}, err
		}
		return current.send(ctx, allowTools, emitText)
	}
	return answered, err
}

func (current *openAIExchange) send(ctx context.Context, allowTools bool, emitText func(text string)) (reply, error) {
	input := make(responses.ResponseInputParam, 0, len(current.history)+len(current.added))
	for _, item := range slices.Concat(current.history, current.added) {
		input = append(input, param.Override[responses.ResponseInputItemUnionParam](item))
	}
	current.request.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: input}
	current.request.ToolChoice = responses.ResponseNewParamsToolChoiceUnion{}
	if !allowTools {
		current.request.ToolChoice.OfToolChoiceMode = param.NewOpt(responses.ToolChoiceOptionsNone)
	}
	stream := current.service.NewStreaming(ctx, current.request)
	defer stream.Close()
	var answer *responses.Response
	for stream.Next() {
		switch event := stream.Current().AsAny().(type) {
		case responses.ResponseTextDeltaEvent:
			emitText(event.Delta)
		case responses.ResponseCompletedEvent:
			answer = &event.Response
		case responses.ResponseIncompleteEvent:
			answer = &event.Response
		case responses.ResponseFailedEvent:
			return reply{}, openAIFailure(string(event.Response.Error.Code), event.Response.Error.Message)
		case responses.ResponseErrorEvent:
			return reply{}, openAIFailure(event.Code, event.Message)
		}
	}
	if err := stream.Err(); err != nil {
		return reply{}, err
	}
	if ctx.Err() != nil {
		return reply{}, context.Cause(ctx)
	}
	if answer == nil {
		return reply{}, errors.New("the connection to OpenAI broke off; try again")
	}
	answered := reply{contextTokens: answer.Usage.InputTokens + answer.Usage.OutputTokens}
	declined := false
	for _, item := range answer.Output {
		// sent again exactly as it came, with the encrypted reasoning
		current.added = append(current.added, json.RawMessage(item.RawJSON()))
		switch output := item.AsAny().(type) {
		case responses.ResponseFunctionToolCall:
			answered.calls = append(answered.calls, toolCall{id: output.CallID, name: output.Name, arguments: validArguments(output.Arguments)})
		case responses.ResponseOutputMessage:
			for _, content := range output.Content {
				declined = declined || content.Type == "refusal"
			}
		}
	}
	if declined {
		return reply{}, errDeclined
	}
	if answer.Status == responses.ResponseStatusIncomplete {
		switch {
		case answer.IncompleteDetails.Reason == "content_filter":
			return reply{}, errDeclined
		case answer.IncompleteDetails.Reason != "max_output_tokens":
			return reply{}, fmt.Errorf("the model stopped unexpectedly (%s); try again", answer.IncompleteDetails.Reason)
		case len(answered.calls) > 0:
			return reply{}, errAnswerTooLong
		}
		answered.notice = answerCutShort
	}
	return answered, nil
}

func openAIFailure(code string, message string) error {
	if code == "context_length_exceeded" {
		return ErrTooLong
	}
	return fmt.Errorf("OpenAI could not answer: %s", message)
}

func (provider openAI) steps(savedMessages json.RawMessage) ([]step, error) {
	var items []struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		CallID    string          `json:"call_id"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Output    string          `json:"output"`
	}
	if err := json.Unmarshal(savedMessages, &items); err != nil {
		return nil, fmt.Errorf("read the saved chat: %w", err)
	}
	var steps []step
	for _, item := range items {
		switch {
		case item.Type == "function_call":
			steps = append(steps, step{call: &toolCall{id: item.CallID, name: item.Name, arguments: json.RawMessage(item.Arguments)}})
		case item.Type == "function_call_output":
			steps = append(steps, step{result: &toolResult{callID: item.CallID, text: item.Output}})
		case item.Role == "user":
			var text string
			if err := json.Unmarshal(item.Content, &text); err != nil {
				return nil, fmt.Errorf("read the saved chat: %w", err)
			}
			steps = append(steps, step{userText: text})
		case item.Role == "assistant":
			var text string
			if json.Unmarshal(item.Content, &text) != nil { // a list in an answer, plain text in a translated one
				var parts []struct {
					Text string `json:"text"`
				}
				if err := json.Unmarshal(item.Content, &parts); err != nil {
					return nil, fmt.Errorf("read the saved chat: %w", err)
				}
				for _, part := range parts {
					text += part.Text
				}
			}
			steps = append(steps, step{modelText: text})
		}
		// reasoning is readable only to OpenAI
	}
	return steps, nil
}

// openAIItems writes steps as items of the Responses API.
func openAIItems(steps []step) ([]json.RawMessage, error) {
	var items []json.RawMessage
	for _, current := range steps {
		var item responses.ResponseInputItemUnionParam
		switch {
		case current.userText != "":
			item = responses.ResponseInputItemParamOfMessage(current.userText, responses.EasyInputMessageRoleUser)
		case current.modelText != "":
			item = responses.ResponseInputItemParamOfMessage(current.modelText, responses.EasyInputMessageRoleAssistant)
		case current.call != nil:
			item = responses.ResponseInputItemParamOfFunctionCall(string(validArguments(string(current.call.arguments))), current.call.id, current.call.name)
		case current.result != nil:
			item = responses.ResponseInputItemParamOfFunctionCallOutput(current.result.text)
			item.OfFunctionCallOutput.CallID = param.NewOpt(current.result.callID)
		default:
			continue
		}
		encodedItem, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		items = append(items, encodedItem)
	}
	return items, nil
}
