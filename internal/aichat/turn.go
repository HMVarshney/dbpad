package aichat

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"dbpad/internal/store"
)

var (
	errUnexpectedAnswer = errors.New("the model gave an unexpected answer; try again")
	errAnswerTooLong    = errors.New("the answer became too long; ask for less at once")
	errEmptyAnswer      = errors.New("the model gave an empty answer; try again")
	errDeclined         = errors.New("the model declined to answer this question")
)

const answerCutShort = "The answer was cut short because it became too long."

// turnRun is one question until its answer.
type turnRun struct {
	service  *Service
	ctx      context.Context
	stop     context.CancelCauseFunc
	provider *registeredProvider
	apiKey   string
	chat     store.Chat
	history  []store.ChatTurn
	question []string

	exchange      exchange
	contextTokens int64

	emitMutex sync.Mutex
	emitEvent func(Event) error
	// shownEvents is what was sent, with the text in one piece, to show the chat again later.
	shownEvents []Event
}

// emit sends an event; when nobody reads any more the turn ends.
func (turn *turnRun) emit(event Event) {
	turn.emitMutex.Lock()
	defer turn.emitMutex.Unlock()
	lastPosition := len(turn.shownEvents) - 1
	switch {
	case event.Type == "started":
	case event.Type == "text" && lastPosition >= 0 && turn.shownEvents[lastPosition].Type == "text":
		turn.shownEvents[lastPosition].Text += event.Text
	default:
		turn.shownEvents = append(turn.shownEvents, event)
	}
	if err := turn.emitEvent(event); err != nil {
		turn.stop(errStopped)
	}
}

func (turn *turnRun) run() (notice string, err error) {
	model, err := turn.provider.model(turn.ctx, turn.apiKey, turn.chat.Model)
	if err != nil {
		return "", err
	}
	if turn.contextTokens > model.contextLimit {
		return "", ErrTooLong
	}
	session, releaseTools, err := turn.service.tools.use(turn.ctx)
	if err != nil {
		return "", err
	}
	defer releaseTools()
	tools, err := listTools(turn.ctx, session)
	if err != nil {
		return "", fmt.Errorf("list the tools of dbpad-mcp: %w", err)
	}
	instructions := systemPrompt
	if initialized := session.InitializeResult(); initialized != nil {
		instructions += "\n\n" + initialized.Instructions
	}
	history, err := turn.service.readableHistory(turn.history, turn.provider.id)
	if err != nil {
		return "", err
	}
	turn.exchange, err = turn.provider.startExchange(turn.apiKey, exchangeSetup{
		chatID: turn.chat.ID, model: model, instructions: instructions, tools: tools, history: history, question: turn.question,
		showCall: func(call toolCall) { turn.emit(turn.service.describeCall(call.id, call.name, call.arguments)) },
		showResult: func(result toolResult, duration time.Duration) {
			if result.failed && turn.ctx.Err() != nil {
				result.text = errStopped.Error() // not what the program tells its model about it
			}
			turn.emit(toolOutcome{text: result.text, failed: result.failed, duration: duration}.event(result.callID))
		}})
	if err != nil {
		return "", err
	}
	for round := 0; ; round++ {
		isLastRound := round == maxToolRounds || turn.contextTokens > model.contextLimit
		if isLastRound {
			notice = "The model had to stop looking things up because this question became too long, so the answer may be incomplete."
		}
		wroteText := false
		answered, err := turn.exchange.ask(turn.ctx, !isLastRound, func(text string) {
			if text != "" {
				wroteText = true
				turn.emit(Event{Type: "text", Text: text})
			}
		})
		if err != nil {
			return "", err
		}
		if turn.ctx.Err() != nil {
			return "", context.Cause(turn.ctx)
		}
		turn.contextTokens = answered.contextTokens
		if answered.notice != "" {
			notice = answered.notice
		}
		if len(answered.calls) == 0 {
			// without text there is nothing to show, and the providers may refuse a chat that contains such an answer
			if !wroteText && notice == answerCutShort {
				return "", errAnswerTooLong
			}
			if !wroteText {
				return "", errEmptyAnswer
			}
			return notice, nil
		}
		if isLastRound {
			return "", errUnexpectedAnswer
		}
		if wroteText {
			turn.emit(Event{Type: "text", Text: "\n\n"}) // what follows the tool calls is a new paragraph
		}
		turn.exchange.addResults(turn.runTools(session, answered.calls))
		if turn.ctx.Err() != nil {
			return "", context.Cause(turn.ctx)
		}
	}
}

// runTools runs the calls of one answer at the same time; dbpad-mcp limits how many really do. Results keep the order.
func (turn *turnRun) runTools(session *mcp.ClientSession, calls []toolCall) []toolResult {
	results := make([]toolResult, len(calls))
	var running sync.WaitGroup
	for _, call := range calls {
		turn.emit(turn.service.describeCall(call.id, call.name, call.arguments))
	}
	for index, call := range calls {
		running.Go(func() {
			outcome := callTool(turn.ctx, session, call.name, call.arguments)
			turn.emit(outcome.event(call.id))
			results[index] = toolResult{callID: call.id, text: outcome.text, failed: outcome.failed}
		})
	}
	running.Wait()
	return results
}
