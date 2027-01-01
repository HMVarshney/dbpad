package aichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

const claudeProviderID = "anthropic"

// claude answers with Anthropic's models.
type claude struct{ clientOptions []option.RequestOption }

// client ignores ANTHROPIC_* variables: a key or address from the environment must not replace what the user set here.
func (provider claude) client(apiKey string) anthropic.Client {
	options := []option.RequestOption{option.WithoutEnvironmentDefaults(), option.WithAPIKey(apiKey)}
	return anthropic.NewClient(append(options, provider.clientOptions...)...)
}

func (provider claude) describeError(err error) error {
	var apiError *anthropic.Error
	if errors.As(err, &apiError) {
		return describeStatus("Anthropic", apiError.StatusCode, apiError.RequestID, apiError.Message)
	}
	return describeConnectionError("Anthropic", err)
}

// listModels returns the newest first.
func (provider claude) listModels(ctx context.Context, apiKey string) ([]modelDetails, error) {
	client := provider.client(apiKey)
	var available []anthropic.ModelInfo
	pages := client.Models.ListAutoPaging(ctx, anthropic.ModelListParams{Limit: anthropic.Int(100)})
	for pages.Next() {
		if model := pages.Current(); model.Lifecycle != anthropic.ModelInfoLifecycleRetired {
			available = append(available, model)
		}
	}
	if err := pages.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(available, func(left anthropic.ModelInfo, right anthropic.ModelInfo) int {
		return right.CreatedAt.Compare(left.CreatedAt)
	})
	models := make([]modelDetails, len(available))
	for index, model := range available {
		models[index] = modelDetails{id: model.ID, displayName: model.DisplayName, contextLimit: claudeContextLimit(model), native: model}
	}
	return models, nil
}

type claudeExchange struct {
	client  anthropic.Client
	request anthropic.BetaMessageNewParams
	// earlierMessages is how many messages of the request belong to earlier questions.
	earlierMessages int
}

func (provider claude) startExchange(apiKey string, setup exchangeSetup) (exchange, error) {
	model, isClaudeModel := setup.model.native.(anthropic.ModelInfo)
	if !isClaudeModel {
		return nil, fmt.Errorf("%s is not a Claude model", setup.model.id)
	}
	var messages []anthropic.BetaMessageParam
	for _, turn := range setup.history {
		if turn.Provider != claudeProviderID {
			messages = append(messages, claudeMessages(turn.steps)...)
			continue
		}
		var savedMessages []json.RawMessage
		if err := json.Unmarshal(turn.Messages, &savedMessages); err != nil {
			return nil, fmt.Errorf("read the saved chat: %w", err)
		}
		for _, savedMessage := range savedMessages {
			// sent again exactly as saved
			messages = append(messages, param.Override[anthropic.BetaMessageParam](savedMessage))
		}
	}
	earlierMessages := len(messages)
	var questionBlocks []anthropic.BetaContentBlockParamUnion
	for _, text := range setup.question {
		questionBlocks = append(questionBlocks, anthropic.NewBetaTextBlock(text))
	}
	request := anthropic.BetaMessageNewParams{
		Model: setup.model.id, Messages: append(messages, anthropic.NewBetaUserMessage(questionBlocks...)), Tools: claudeTools(setup.tools),
		System:       []anthropic.BetaTextBlockParam{{Text: setup.instructions}},
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
	}
	applyModel(&request, model)
	return &claudeExchange{client: provider.client(apiKey), request: request, earlierMessages: earlierMessages}, nil
}

func claudeTools(definitions []toolDefinition) []anthropic.BetaToolUnionParam {
	var tools []anthropic.BetaToolUnionParam
	for _, definition := range definitions {
		inputSchema := anthropic.BetaToolInputSchemaParam{Properties: definition.schema.Properties, Required: definition.schema.Required}
		if definition.schema.AdditionalProperties != nil {
			inputSchema.ExtraFields = map[string]any{"additionalProperties": definition.schema.AdditionalProperties}
		}
		tools = append(tools, anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{
			Name: definition.name, Description: anthropic.String(definition.description), InputSchema: inputSchema}})
	}
	return tools
}

func (current *claudeExchange) newMessages() (json.RawMessage, error) {
	return json.Marshal(current.request.Messages[current.earlierMessages:])
}

func (current *claudeExchange) addResults(results []toolResult) {
	var blocks []anthropic.BetaContentBlockParamUnion
	for _, result := range results {
		blocks = append(blocks, anthropic.NewBetaToolResultBlock(result.callID, result.text, result.failed))
	}
	current.request.Messages = append(current.request.Messages, anthropic.NewBetaUserMessage(blocks...))
}

func (current *claudeExchange) ask(ctx context.Context, allowTools bool, emitText func(text string)) (reply, error) {
	current.request.ToolChoice = anthropic.BetaToolChoiceUnionParam{}
	if !allowTools {
		current.request.ToolChoice.OfNone = &anthropic.BetaToolChoiceNoneParam{}
	}
	stream := current.client.Beta.Messages.NewStreaming(ctx, current.request)
	defer stream.Close()
	answer := &anthropic.BetaMessage{}
	for stream.Next() {
		event := stream.Current()
		if err := answer.Accumulate(event); err != nil {
			return reply{}, fmt.Errorf("read the answer: %w", err)
		}
		if delta, isDelta := event.AsAny().(anthropic.BetaRawContentBlockDeltaEvent); isDelta {
			if text, isText := delta.Delta.AsAny().(anthropic.BetaTextDelta); isText {
				emitText(text.Text)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return reply{}, err
	}
	if ctx.Err() != nil {
		return reply{}, context.Cause(ctx)
	}
	var answered reply
	if takenOverBy := leaveOutDeclinedParts(answer); takenOverBy != "" {
		answered.notice = fmt.Sprintf("%s declined, so %s answered instead.", current.request.Model, takenOverBy)
	}
	current.request.Messages = append(current.request.Messages, answer.ToParam())
	answered.contextTokens = answer.Usage.InputTokens + answer.Usage.CacheReadInputTokens + answer.Usage.CacheCreationInputTokens + answer.Usage.OutputTokens
	for _, block := range answer.Content {
		if call, isCall := block.AsAny().(anthropic.BetaToolUseBlock); isCall {
			answered.calls = append(answered.calls, toolCall{id: call.ID, name: call.Name, arguments: validArguments(call.JSON.Input.Raw())})
		}
	}
	switch answer.StopReason {
	case "":
		return reply{}, errors.New("the connection to Anthropic broke off; try again")
	case anthropic.BetaStopReasonToolUse:
		if len(answered.calls) == 0 {
			return reply{}, errUnexpectedAnswer
		}
		return answered, nil
	case anthropic.BetaStopReasonEndTurn, anthropic.BetaStopReasonStopSequence:
		answered.calls = nil
		return answered, nil
	case anthropic.BetaStopReasonMaxTokens:
		if len(answered.calls) > 0 {
			return reply{}, errAnswerTooLong
		}
		answered.notice = answerCutShort
		return answered, nil
	case anthropic.BetaStopReasonRefusal:
		return reply{}, errDeclined
	case anthropic.BetaStopReasonModelContextWindowExceeded:
		return reply{}, ErrTooLong
	}
	return reply{}, fmt.Errorf("the model stopped unexpectedly (%s); try again", answer.StopReason)
}

func (provider claude) steps(savedMessages json.RawMessage) ([]step, error) {
	var messages []struct {
		Role    string `json:"role"`
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"content"`
	}
	if err := json.Unmarshal(savedMessages, &messages); err != nil {
		return nil, fmt.Errorf("read the saved chat: %w", err)
	}
	var steps []step
	for _, message := range messages {
		for _, block := range message.Content {
			switch {
			case block.Type == "text" && message.Role == "user":
				steps = append(steps, step{userText: block.Text})
			case block.Type == "text":
				steps = append(steps, step{modelText: block.Text})
			case block.Type == "tool_use":
				steps = append(steps, step{call: &toolCall{id: block.ID, name: block.Name, arguments: block.Input}})
			case block.Type == "tool_result":
				result := &toolResult{callID: block.ToolUseID, failed: block.IsError}
				for _, part := range block.Content {
					result.text += part.Text
				}
				steps = append(steps, step{result: result})
			}
			// thinking is readable only to the model that wrote it
		}
	}
	return steps, nil
}

// claudeMessages writes what another provider answered as messages of Claude.
func claudeMessages(steps []step) []anthropic.BetaMessageParam {
	var messages []anthropic.BetaMessageParam
	addUser := func(block anthropic.BetaContentBlockParamUnion) {
		if lastPosition := len(messages) - 1; lastPosition >= 0 && messages[lastPosition].OfUser != nil {
			messages[lastPosition].OfUser.Content = append(messages[lastPosition].OfUser.Content, block)
			return
		}
		messages = append(messages, anthropic.NewBetaUserMessage(block))
	}
	addAssistant := func(block anthropic.BetaContentBlockParamUnion) {
		if lastPosition := len(messages) - 1; lastPosition >= 0 && messages[lastPosition].OfAssistant != nil {
			messages[lastPosition].OfAssistant.Content = append(messages[lastPosition].OfAssistant.Content, block)
			return
		}
		messages = append(messages, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: []anthropic.BetaContentBlockParamUnion{block}}})
	}
	for _, current := range steps {
		switch {
		case current.userText != "":
			addUser(anthropic.NewBetaTextBlock(current.userText))
		case current.modelText != "":
			addAssistant(anthropic.NewBetaTextBlock(current.modelText))
		case current.call != nil:
			addAssistant(anthropic.NewBetaToolUseBlock(current.call.id, validArguments(string(current.call.arguments)), current.call.name))
		case current.result != nil:
			addUser(anthropic.NewBetaToolResultBlock(current.result.callID, current.result.text, current.result.failed))
		}
	}
	return messages
}

// leaveOutDeclinedParts prepares an answer that another model took over midway: the thinking and tool calls of the model
// that declined must neither run nor be sent back, its text and the block that marks the change stay. It returns the
// model that took over, "" when none did.
func leaveOutDeclinedParts(answer *anthropic.BetaMessage) string {
	lastChange, takenOverBy := -1, ""
	for position, block := range answer.Content {
		if change, isChange := block.AsAny().(anthropic.BetaFallbackBlock); isChange {
			lastChange, takenOverBy = position, change.To.Model
		}
	}
	var keptBlocks []anthropic.BetaContentBlockUnion
	for position, block := range answer.Content {
		if position >= lastChange || block.Type == "text" || block.Type == "fallback" {
			keptBlocks = append(keptBlocks, block)
		}
	}
	answer.Content = keptBlocks
	return takenOverBy
}

// modelsWithFallback accept the fallbacks parameter: a question they wrongly decline is answered by another Claude model.
var modelsWithFallback = []string{"claude-fable-5-2", "claude-mythos-5-2", "claude-fable-5-1", "claude-mythos-5-1", "claude-fable-5", "claude-opus-5-6", "claude-opus-5-5", "claude-opus-5", "claude-sonnet-5-6", "claude-sonnet-5-5"}

// modelsTyingThinkingToChat refuse earlier thinking once the instructions or tools have changed, which an update of dbpad
// does to every saved chat. They are told to go on without that thinking instead.
var modelsTyingThinkingToChat = []string{"claude-fable-5-2", "claude-mythos-5-2", "claude-fable-5-1", "claude-mythos-5-1", "claude-opus-5-6", "claude-opus-5-5",
	"claude-sonnet-5-6", "claude-sonnet-5-5", "claude-haiku-5-5"}

// applyModel sets what differs between models; a setting a model does not know is an error there.
func applyModel(request *anthropic.BetaMessageNewParams, model anthropic.ModelInfo) {
	request.MaxTokens = answerLimit(model)
	// needed by every model: a saved chat may contain the mark of an earlier change of model
	request.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	if model.Capabilities.Effort.Medium.Supported {
		request.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortMedium}
	}
	if model.Capabilities.Thinking.Types.Adaptive.Supported {
		thinking := &anthropic.BetaThinkingConfigAdaptiveParam{}
		if slices.Contains(modelsTyingThinkingToChat, model.ID) {
			thinking.BlockBinding.PrefixMismatchBehavior = anthropic.BetaThinkingPrefixMismatchBehaviorDropBlock
			request.Betas = append(request.Betas, anthropic.AnthropicBetaThinkingBindingControls2026_08_01)
		}
		request.Thinking = anthropic.BetaThinkingConfigParamUnion{OfAdaptive: thinking}
	}
	if slices.Contains(modelsWithFallback, model.ID) {
		request.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
}

func answerLimit(model anthropic.ModelInfo) int64 {
	if model.MaxTokens > 0 {
		return min(maxAnswerTokens, model.MaxTokens)
	}
	return maxAnswerTokens
}

// claudeContextLimit leaves room for one more answer and its tool results.
func claudeContextLimit(model anthropic.ModelInfo) int64 {
	if model.MaxInputTokens > 0 {
		return min(maxContextTokens, model.MaxInputTokens-2*answerLimit(model))
	}
	return maxContextTokens
}
