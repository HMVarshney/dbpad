package redissource

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

var _ core.WriteRightsSource = (*Source)(nil)

const invalidArgument = "dbpad-invalid"

// invalidWrites returns write commands that no server can carry out: each has an argument Redis rejects before it
// touches a key. Redis looks at the user's rights first, so the error tells whether the user may run the command.
// Commands without such an argument (DEL, FLUSHDB) must not be added.
func invalidWrites(key string) [][]any {
	return [][]any{
		{"set", key, "value", invalidArgument},
		{"expire", key, invalidArgument},
		{"hincrby", key, "field", invalidArgument},
		{"linsert", key, invalidArgument, "pivot", "value"},
		{"spop", key, invalidArgument},
		{"zadd", key, invalidArgument, "member"},
		{"xadd", key, invalidArgument, "field", "value"},
	}
}

type writeAnswer int

const (
	writeRefused writeAnswer = iota
	writeAllowed
	// writeKeyRefused: the command is allowed, but not on the key that was tried.
	writeKeyRefused
	writeUnknown
)

func readWriteAnswer(err error) writeAnswer {
	var serverError redis.Error
	switch {
	case err == nil:
		return writeAllowed
	case !errors.As(err, &serverError):
		return writeUnknown
	}
	code, text, _ := strings.Cut(serverError.Error(), " ")
	switch code {
	case "NOPERM":
		if strings.Contains(text, "permissions to run") {
			return writeRefused
		}
		return writeKeyRefused
	case "ERR":
		if strings.Contains(text, "unknown command") {
			return writeRefused // renamed or removed on this server
		}
		return writeAllowed
	case "OOM", "MISCONF", "NOREPLICAS": // states of the server, looked at after the user's rights
		return writeAllowed
	}
	return writeUnknown
}

// WriteRights names the write commands the user may run; nothing is written (see invalidWrites).
func (source *Source) WriteRights(ctx context.Context) ([]string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	key := "dbpad-permission-check-" + rand.Text()
	var allowedCommands, keyRefusedCommands []string
	for _, command := range invalidWrites(key) {
		commandName := strings.ToUpper(command[0].(string))
		err := source.redisClient.Do(ctx, command...).Err()
		switch readWriteAnswer(err) {
		case writeAllowed:
			allowedCommands = append(allowedCommands, commandName)
		case writeKeyRefused:
			keyRefusedCommands = append(keyRefusedCommands, commandName)
		case writeUnknown:
			return nil, fmt.Errorf("%s: %w", commandName, err)
		}
	}
	if len(allowedCommands) > 0 {
		return []string{"keys, with " + strings.Join(allowedCommands, ", ")}, nil
	}
	if len(keyRefusedCommands) > 0 {
		return nil, fmt.Errorf("it may run %s, but not on every key, so dbpad cannot tell whether it can write to some", strings.Join(keyRefusedCommands, ", "))
	}
	return nil, nil
}
