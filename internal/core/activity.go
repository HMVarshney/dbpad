package core

import "context"

// ActivityQueryLimit caps the statement text of one activity entry (the UI shows a short preview).
const ActivityQueryLimit = 2000

// ActivityEntry is one statement (or idle-in-transaction session) running on the server right now.
type ActivityEntry struct {
	// ID identifies the entry for CancelActivity: the backend pid (Postgres) or the query_id (ClickHouse).
	ID       string `json:"id"`
	User     string `json:"user"`
	Database string `json:"database"`
	// State is the Postgres session state ("active", "idle in transaction", …); ClickHouse entries are "running".
	State string `json:"state"`
	// DurationMs is how long the statement has run (idle in transaction: how long the transaction has been open).
	DurationMs int64  `json:"durationMs"`
	Query      string `json:"query"`
	// Wait is the Postgres wait event ("Lock:transactionid"); empty when not waiting.
	Wait string `json:"wait,omitempty"`
	// BlockedBy lists the Postgres pids this statement waits for.
	BlockedBy []int `json:"blockedBy,omitempty"`
	// Application is application_name (Postgres) or the client name (ClickHouse).
	Application   string `json:"application,omitempty"`
	ClientAddress string `json:"clientAddress,omitempty"`
	// ReadRows and MemoryBytes are ClickHouse only.
	ReadRows    int64 `json:"readRows,omitempty"`
	MemoryBytes int64 `json:"memoryBytes,omitempty"`
}

// ActivitySource is implemented by sources that can list and cancel the statements running on the server.
// It uses the explorer's own connection, never a tab session, and never changes data: cancel only stops a
// statement (pg_cancel_backend / KILL QUERY); it does not terminate sessions.
type ActivitySource interface {
	// Activity lists the running statements of the connection's own database user (other users' are never shown),
	// longest running first. The explorer's own statement is left out.
	Activity(ctx context.Context) ([]ActivityEntry, error)
	// CancelActivity stops the statement with the given entry ID. A statement that already finished is not an error.
	CancelActivity(ctx context.Context, entryID string) error
}
