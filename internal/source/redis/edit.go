package redissource

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

// bareWord is a command argument rendered without quotes (keywords such as KEEPTTL).
type bareWord string

// editCommand is one command of an edit. Its arguments are sent to the server as they are; the preview
// renders the same arguments (strings quoted, numbers and bare words as they are), so preview and apply cannot differ.
type editCommand struct {
	name      string
	arguments []any
}

func (command editCommand) sendArguments() []any {
	sent := make([]any, 0, len(command.arguments)+1)
	sent = append(sent, command.name)
	for _, argument := range command.arguments {
		if word, isBare := argument.(bareWord); isBare {
			sent = append(sent, string(word))
		} else {
			sent = append(sent, argument)
		}
	}
	return sent
}

func (command editCommand) preview() string {
	rendered := make([]string, 0, len(command.arguments)+1)
	rendered = append(rendered, command.name)
	for _, argument := range command.arguments {
		switch typedArgument := argument.(type) {
		case string:
			rendered = append(rendered, QuoteArgument(typedArgument))
		case bareWord:
			rendered = append(rendered, string(typedArgument))
		case float64:
			rendered = append(rendered, strconv.FormatFloat(typedArgument, 'g', -1, 64))
		default:
			rendered = append(rendered, fmt.Sprint(typedArgument))
		}
	}
	return strings.Join(rendered, " ")
}

// keyTypeOfOperation is the key type an edit operation needs; "" for operations valid on any key.
var keyTypeOfOperation = map[string]string{
	"set": "string", "hset": "hash", "hdel": "hash", "lset": "list", "rpush": "list", "sadd": "set", "srem": "set",
	"zadd": "zset", "zrem": "zset", "xdel": "stream", "expire": "", "persist": "", "unlink": "",
}

func invalidEdit(format string, arguments ...any) error {
	return fmt.Errorf("%w: %s", core.ErrInvalidKeyValueRequest, fmt.Sprintf(format, arguments...))
}

// buildEditCommands validates the edits against the expected key type and turns them into commands.
// keyType "" means the key is being created: its type-specific edits must all be of one type.
func buildEditCommands(key string, keyType string, edits []core.KeyEdit) ([]editCommand, error) {
	if len(edits) == 0 {
		return nil, invalidEdit("no edits")
	}
	commands := make([]editCommand, 0, len(edits))
	createdType := ""
	for _, edit := range edits {
		operationKeyType, known := keyTypeOfOperation[edit.Op]
		if !known {
			return nil, invalidEdit("unknown edit operation %q", edit.Op)
		}
		if operationKeyType != "" {
			if keyType != "" && operationKeyType != keyType {
				return nil, invalidEdit("%s does not apply to a %s key", edit.Op, keyType)
			}
			if keyType == "" && createdType != "" && operationKeyType != createdType {
				return nil, invalidEdit("%s and a %s edit cannot create one key", edit.Op, createdType)
			}
			createdType = operationKeyType
		}
		switch edit.Op {
		case "set":
			commands = append(commands, editCommand{"SET", []any{key, edit.Value, bareWord("KEEPTTL")}})
		case "hset":
			commands = append(commands, editCommand{"HSET", []any{key, edit.Field, edit.Value}})
		case "hdel":
			commands = append(commands, editCommand{"HDEL", []any{key, edit.Field}})
		case "lset":
			commands = append(commands, editCommand{"LSET", []any{key, edit.Index, edit.Value}})
		case "rpush":
			commands = append(commands, editCommand{"RPUSH", []any{key, edit.Value}})
		case "sadd":
			commands = append(commands, editCommand{"SADD", []any{key, edit.Member}})
		case "srem":
			commands = append(commands, editCommand{"SREM", []any{key, edit.Member}})
		case "zadd":
			commands = append(commands, editCommand{"ZADD", []any{key, edit.Score, edit.Member}})
		case "zrem":
			commands = append(commands, editCommand{"ZREM", []any{key, edit.Member}})
		case "xdel":
			commands = append(commands, editCommand{"XDEL", []any{key, edit.ID}})
		case "expire":
			if edit.TTLMs <= 0 {
				return nil, invalidEdit("expire needs ttlMs > 0")
			}
			commands = append(commands, editCommand{"PEXPIRE", []any{key, edit.TTLMs}})
		case "persist":
			commands = append(commands, editCommand{"PERSIST", []any{key}})
		case "unlink":
			commands = append(commands, editCommand{"UNLINK", []any{key}})
		}
	}
	return commands, nil
}

func previewTexts(commands []editCommand) []string {
	texts := make([]string, len(commands))
	for index, command := range commands {
		texts[index] = command.preview()
	}
	return texts
}

// PreviewEdits renders the commands ApplyEdits would run, quoted like redis-cli.
func (source *Source) PreviewEdits(key string, keyType string, edits []core.KeyEdit) ([]string, error) {
	commands, err := buildEditCommands(key, keyType, edits)
	if err != nil {
		return nil, err
	}
	return previewTexts(commands), nil
}

// ApplyEdits checks the key's type and runs all edits in one MULTI/EXEC. The key is WATCHed, so a change by
// someone else between the check and EXEC aborts the transaction (core.ErrKeyTypeMismatch: reload and retry).
func (source *Source) ApplyEdits(ctx context.Context, key string, keyType string, edits []core.KeyEdit) ([]string, error) {
	commands, err := buildEditCommands(key, keyType, edits)
	if err != nil {
		return nil, err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()

	currentKeyType := ""
	transactionBody := func(transaction *redis.Tx) error {
		foundType, err := transaction.Type(ctx, key).Result()
		if err != nil {
			return err
		}
		if foundType == "none" {
			foundType = ""
		}
		currentKeyType = foundType
		if foundType != keyType {
			return core.ErrKeyTypeMismatch
		}
		_, err = transaction.TxPipelined(ctx, func(pipeline redis.Pipeliner) error {
			for _, command := range commands {
				pipeline.Do(ctx, command.sendArguments()...)
			}
			return nil
		})
		return err
	}
	err = source.redisClient.Watch(ctx, transactionBody, key)
	switch {
	case errors.Is(err, core.ErrKeyTypeMismatch):
		if currentKeyType == "" {
			return nil, fmt.Errorf("%w: the key does not exist", core.ErrKeyTypeMismatch)
		}
		return nil, fmt.Errorf("%w: the key is a %s now", core.ErrKeyTypeMismatch, currentKeyType)
	case errors.Is(err, redis.TxFailedErr):
		return nil, fmt.Errorf("%w: the key was changed by someone else while editing; reload it", core.ErrKeyTypeMismatch)
	case err != nil:
		return nil, err
	}
	return previewTexts(commands), nil
}
