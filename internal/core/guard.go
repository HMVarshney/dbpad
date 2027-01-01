package core

import (
	"errors"
	"time"
)

// QueryGuard marks a statement as written by a model: one reading statement, in server-enforced read-only mode, with
// limits it cannot lift. It narrows what a mistake or an injected instruction can do. The boundary is still the
// database user's own rights, because a function the user may call can have side effects no SQL check sees.
type QueryGuard struct {
	// Timeout is enforced by the server.
	Timeout time.Duration
	// MaxRowsToRead refuses a larger scan (ClickHouse only; 0 = no limit).
	MaxRowsToRead int64
	// Explain shows the statement's plan instead of running it.
	Explain bool
}

// ErrGuardRefused is wrapped by the reason a guarded statement was not sent to the server.
var ErrGuardRefused = errors.New("not allowed for AI access")

// SupportsAI reports the kinds AI access can be turned on for.
func SupportsAI(kind Kind) bool {
	switch kind {
	case KindPostgres, KindClickHouse, KindRedis, KindS3:
		return true
	}
	return false
}
