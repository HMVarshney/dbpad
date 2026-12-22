package core

import (
	"context"
	"errors"
	"time"
)

// KeyValueSource is implemented by kinds with the keyvalue capability
// (Redis, Valkey). It has no per-tab sessions: every call is one user action
// answered on the source's own connection pool. core never imports a driver.
type KeyValueSource interface {
	Source
	// Databases lists the databases that hold keys and how many databases the server has.
	Databases(ctx context.Context) (KeyValueDatabases, error)
	// ScanKeys pages through the keyspace with SCAN (never KEYS).
	ScanKeys(ctx context.Context, request KeyScanRequest) (KeyPage, error)
	// KeyDetail describes one key; ErrKeyNotFound when it does not exist.
	KeyDetail(ctx context.Context, key string) (KeyDetail, error)
	// ValuePage returns one page of a key's content; ErrKeyNotFound when it does not exist.
	ValuePage(ctx context.Context, request ValuePageRequest) (ValuePage, error)
	// PreviewEdits renders the exact commands ApplyEdits would run, quoted like redis-cli.
	PreviewEdits(key string, keyType string, edits []KeyEdit) ([]string, error)
	// ApplyEdits runs all edits in one MULTI/EXEC after checking the key's type
	// (ErrKeyTypeMismatch). It returns the commands that ran.
	ApplyEdits(ctx context.Context, key string, keyType string, edits []KeyEdit) ([]string, error)
	// Execute runs one command line of the console. Refused commands return a *CommandRefusal.
	Execute(ctx context.Context, commandLine string, confirmation string) (CommandResult, error)
}

var (
	// ErrKeyNotFound is returned when a key does not exist.
	ErrKeyNotFound = errors.New("key does not exist")
	// ErrKeyTypeMismatch is returned when an edit expects another key type than the key has now.
	ErrKeyTypeMismatch = errors.New("the key's type changed")
	// ErrInvalidKeyValueRequest is wrapped by errors about malformed requests (bad cursor, bad edit).
	ErrInvalidKeyValueRequest = errors.New("invalid request")
	// ErrKeyValueNotSupported is returned for a profile whose kind has no keyvalue capability.
	ErrKeyValueNotSupported = errors.New("this connection does not support keys")
)

// RefusalReason says why a console command was not run.
type RefusalReason string

const (
	// RefusalInvalid: the line is empty or cannot be split into arguments (HTTP 400).
	RefusalInvalid RefusalReason = "invalid"
	// RefusalNotSupported: the command is never run by dbpad (HTTP 400).
	RefusalNotSupported RefusalReason = "notSupported"
	// RefusalReadOnly: the profile is read-only and the command is not on the read allowlist (HTTP 403).
	RefusalReadOnly RefusalReason = "readOnly"
	// RefusalConfirmationRequired: a dangerous command needs the typed connection name (HTTP 428).
	RefusalConfirmationRequired RefusalReason = "confirmationRequired"
)

// CommandRefusal is returned by Execute when the command was not sent to the server.
type CommandRefusal struct {
	Reason  RefusalReason
	Message string
}

func (refusal *CommandRefusal) Error() string { return refusal.Message }

// KeyValueDatabase is one database that holds keys (from INFO keyspace).
type KeyValueDatabase struct {
	Index   int   `json:"index"`
	Keys    int64 `json:"keys"`
	Expires int64 `json:"expires"`
}

// KeyValueDatabases is the answer of Databases. Count is the number of databases the server has.
type KeyValueDatabases struct {
	Databases []KeyValueDatabase `json:"databases"`
	Count     int                `json:"count"`
}

// KeyScanRequest is one page of the keyspace. Match is a glob ("" = all), Cursor
// "" or "0" starts, Count is how many keys to gather at least (default 1000, max 5000).
type KeyScanRequest struct {
	Match  string
	Cursor string
	Count  int
}

// KeyInfo is one key of a page. TTLMs: -1 = no expiry, -2 = gone.
type KeyInfo struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	TTLMs int64  `json:"ttlMs"`
}

// KeyPage is one page of keys; Cursor "0" with Done means the scan finished.
type KeyPage struct {
	Keys   []KeyInfo `json:"keys"`
	Cursor string    `json:"cursor"`
	Done   bool      `json:"done"`
}

// KeyDetail describes one key. MemoryBytes and Encoding are omitted when the server refuses the command.
type KeyDetail struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	TTLMs       int64  `json:"ttlMs"`
	Length      int64  `json:"length"`
	MemoryBytes *int64 `json:"memoryBytes,omitempty"`
	Encoding    string `json:"encoding,omitempty"`
}

// ValuePageRequest asks for one page of a key's content.
type ValuePageRequest struct {
	Key    string
	Cursor string
	Count  int // default 500, max 5000
	Match  string
}

// ValuePage is one page of a key's content as grid columns and rows.
type ValuePage struct {
	Type      string   `json:"type"`
	Columns   []Column `json:"columns"`
	Rows      [][]any  `json:"rows"`
	Next      string   `json:"next,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

// KeyEdit is one edit of a key; Op selects which other fields are used.
type KeyEdit struct {
	Op     string  `json:"op"`
	Value  string  `json:"value"`
	Field  string  `json:"field"`
	Index  int64   `json:"index"`
	Member string  `json:"member"`
	Score  float64 `json:"score"`
	ID     string  `json:"id"`
	TTLMs  int64   `json:"ttlMs"`
}

// CommandResult is the answer of a console command. Reply is already converted
// for JSON (see ReplyMap and ReplyError). HistoryStatement is the command as it
// goes to the history, with secrets masked; empty when the command was not sent.
type CommandResult struct {
	Reply            any
	Duration         time.Duration
	HistoryStatement string
}

// ReplyMap is a RESP map reply: ordered key/value pairs.
type ReplyMap struct {
	Map [][2]any `json:"map"`
}

// ReplyError is an error reply of the server (not a transport failure).
type ReplyError struct {
	Error string `json:"error"`
}
