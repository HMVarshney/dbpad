package redissource

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

// maxSafeInteger is the largest integer a JavaScript number holds exactly.
const maxSafeInteger = 1<<53 - 1

// ConvertReply turns a go-redis reply into the console's JSON shape: nil -> nil, integers -> number (string
// beyond 2^53), strings -> string (invalid UTF-8 as "\x" hex), arrays -> array, maps -> core.ReplyMap (pairs
// sorted by key, because Go maps have no order), errors -> core.ReplyError.
func ConvertReply(reply any) any {
	switch typedReply := reply.(type) {
	case nil:
		return nil
	case string:
		return displayText(typedReply)
	case []byte:
		return displayText(string(typedReply))
	case int64:
		if typedReply > maxSafeInteger || typedReply < -maxSafeInteger {
			return fmt.Sprint(typedReply)
		}
		return typedReply
	case int:
		return ConvertReply(int64(typedReply))
	case float64:
		if math.IsNaN(typedReply) || math.IsInf(typedReply, 0) {
			return fmt.Sprint(typedReply)
		}
		return typedReply
	case bool:
		if typedReply {
			return int64(1)
		}
		return int64(0)
	case *big.Int:
		return typedReply.String()
	case []any:
		elements := make([]any, len(typedReply))
		for index, element := range typedReply {
			elements[index] = ConvertReply(element)
		}
		return elements
	case map[any]any:
		return convertMap(typedReply)
	case error:
		return core.ReplyError{Error: typedReply.Error()}
	}
	return fmt.Sprint(reply)
}

func convertMap(mapReply map[any]any) core.ReplyMap {
	pairs := make([][2]any, 0, len(mapReply))
	for key, value := range mapReply {
		pairs = append(pairs, [2]any{ConvertReply(key), ConvertReply(value)})
	}
	sort.Slice(pairs, func(first int, second int) bool {
		return fmt.Sprint(pairs[first][0]) < fmt.Sprint(pairs[second][0])
	})
	return core.ReplyMap{Map: pairs}
}

// isServerError reports an error reply of the server (WRONGTYPE, ERR …, NOAUTH …), as opposed to a
// transport failure or a timeout.
func isServerError(err error) bool {
	var serverError redis.Error
	return errors.As(err, &serverError)
}
