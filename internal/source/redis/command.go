package redissource

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

// Execute runs one console command line. The line is split like redis-cli, checked against the policy
// (never-allowed, read allowlist on read-only profiles, dangerous commands need confirmation == profile
// name) and sent as arguments, never as text. A Redis error reply is a normal result (core.ReplyError); only
// transport failures and timeouts are returned as errors.
func (source *Source) Execute(ctx context.Context, commandLine string, confirmation string) (core.CommandResult, error) {
	arguments, err := SplitCommandLine(commandLine)
	if err != nil {
		return core.CommandResult{}, &core.CommandRefusal{Reason: core.RefusalInvalid, Message: err.Error()}
	}
	if len(arguments) == 0 {
		return core.CommandResult{}, &core.CommandRefusal{Reason: core.RefusalInvalid, Message: "empty command"}
	}
	if refusal := source.checkPolicy(arguments, confirmation); refusal != nil {
		return core.CommandResult{}, refusal
	}

	ctx, cancel := withTimeout(ctx)
	defer cancel()
	commandArguments := make([]any, len(arguments))
	for index, argument := range arguments {
		commandArguments[index] = argument
	}
	startedAt := time.Now()
	reply, err := source.redisClient.Do(ctx, commandArguments...).Result()
	result := core.CommandResult{Duration: time.Since(startedAt), HistoryStatement: redactedStatement(commandLine, arguments)}
	switch {
	case errors.Is(err, redis.Nil):
		result.Reply = nil
	case err != nil && isServerError(err):
		result.Reply = core.ReplyError{Error: err.Error()}
	case err != nil:
		return result, err
	default:
		result.Reply = ConvertReply(reply)
	}
	return result, nil
}

// redactedStatement is the history text of a command: the line as typed, unless it carries a secret
// (ACL SETUSER passwords, CONFIG SET of a password setting, MIGRATE AUTH), which is masked.
func redactedStatement(commandLine string, arguments []string) string {
	masked := append([]string(nil), arguments...)
	changed := false
	command, subcommand := commandNames(arguments)
	switch {
	case command == "ACL" && subcommand == "SETUSER":
		for index := 2; index < len(masked); index++ {
			if strings.HasPrefix(masked[index], ">") || strings.HasPrefix(masked[index], "<") || strings.HasPrefix(masked[index], "#") || strings.HasPrefix(masked[index], "!") {
				masked[index] = masked[index][:1] + "***"
				changed = true
			}
		}
	case command == "CONFIG" && subcommand == "SET":
		for index := 2; index+1 < len(masked); index += 2 {
			settingName := strings.ToLower(masked[index])
			if strings.Contains(settingName, "pass") || strings.Contains(settingName, "auth") {
				masked[index+1] = "***"
				changed = true
			}
		}
	case command == "MIGRATE":
		for index := 1; index < len(masked); index++ {
			keyword := strings.ToUpper(masked[index])
			if keyword == "AUTH" && index+1 < len(masked) {
				masked[index+1] = "***"
				changed = true
			} else if keyword == "AUTH2" && index+2 < len(masked) {
				masked[index+2] = "***"
				changed = true
			}
		}
	}
	if !changed {
		return commandLine
	}
	return renderCommand(masked[0], quoteAll(masked[1:]))
}

func quoteAll(arguments []string) []string {
	quoted := make([]string, len(arguments))
	for index, argument := range arguments {
		quoted[index] = QuoteArgument(argument)
	}
	return quoted
}

func renderCommand(name string, renderedArguments []string) string {
	return strings.Join(append([]string{name}, renderedArguments...), " ")
}
