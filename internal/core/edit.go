package core

import (
	"context"
	"errors"
)

var (
	// ErrReadOnlyProfile is returned when an edit is attempted on a read-only profile.
	ErrReadOnlyProfile = errors.New("read-only profile: editing is disabled")
	// ErrTableChanged is returned when the table behind a result is no longer
	// the one the client described.
	ErrTableChanged = errors.New("table changed, re-run the query")
	// ErrEditInvalid is returned when the requested changes are malformed
	// (unknown column, wrong key, …). Nothing was run.
	ErrEditInvalid = errors.New("invalid edit")
	// ErrEditFailed is returned when a change failed or the session cannot take
	// edits. Everything the batch did was rolled back.
	ErrEditFailed = errors.New("edit failed")
)

// EditTarget says whether (and how) a result can be edited.
type EditTarget struct {
	Editable bool   `json:"editable"`
	Reason   string `json:"reason,omitempty"`
	Schema   string `json:"schema,omitempty"`
	Table    string `json:"table,omitempty"`
	TableOID uint32 `json:"tableOid,omitempty"`
	// KeyColumns are the primary key columns of the table, in key order.
	KeyColumns []string `json:"keyColumns,omitempty"`
	// ColumnNames maps a result column index to the table column name, only
	// for result columns that come from the table.
	ColumnNames map[int]string `json:"columnNames,omitempty"`
}

// RowChange is one pending edit.
type RowChange struct {
	// Kind is "update", "insert" or "delete".
	Kind string `json:"kind"`
	// Key maps each primary key column to the row's original value (update, delete).
	Key map[string]any `json:"key,omitempty"`
	// Values maps columns to their new values (update, insert).
	Values map[string]any `json:"values,omitempty"`
}

// EditResult describes an applied batch.
type EditResult struct {
	Applied int `json:"applied"`
	// InUserTransaction is true when the edits ran inside the tab's open
	// transaction and still need the user's COMMIT.
	InUserTransaction bool `json:"inUserTransaction"`
}

// EditableSession is implemented by sessions that support result-grid editing.
type EditableSession interface {
	// DescribeEditable works out from the result columns whether the result is
	// a single-table result with a primary key.
	DescribeEditable(ctx context.Context, columns []Column) (EditTarget, error)
	// PreviewEdits renders the statements with values as literals. For display only.
	PreviewEdits(ctx context.Context, target EditTarget, changes []RowChange) ([]string, error)
	// ApplyEdits runs all changes atomically; each update and delete must hit
	// exactly one row.
	ApplyEdits(ctx context.Context, target EditTarget, changes []RowChange) (EditResult, error)
}
