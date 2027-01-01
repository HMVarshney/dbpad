// Package core holds the source-agnostic parts of dbpad: profiles, the source
// interfaces every module implements, the connection manager and value
// normalization. Modules (internal/source/*) depend on core; core never
// depends on a module.
package core

import (
	"context"
	"time"
)

// Kind identifies a source module.
type Kind string

const (
	KindPostgres   Kind = "postgres"
	KindClickHouse Kind = "clickhouse"
	KindRedis      Kind = "redis"
	// KindS3 is a bucket (or a folder of one) whose Parquet, CSV, TSV and JSON files are queried in place.
	KindS3 Kind = "s3"
)

// Capability is a feature a source kind supports; the UI shows only the
// panels for the capabilities a kind declares.
type Capability string

const (
	CapabilitySQL     Capability = "sql"
	CapabilitySchema  Capability = "schema"
	CapabilityEdit    Capability = "edit"
	CapabilityExplain Capability = "explain"
	CapabilityImport  Capability = "import"
	// CapabilityKeyValue: keys, values and a command console (Redis).
	CapabilityKeyValue Capability = "keyvalue"
	// CapabilityFiles: folders and files to browse (S3).
	CapabilityFiles Capability = "files"
)

// Profile describes how to reach one source. It never contains secrets:
// passwords live in the OS keychain, keyed by profile ID.
type Profile struct {
	ID       string `yaml:"id" json:"id"`
	Name     string `yaml:"name" json:"name"`
	Kind     Kind   `yaml:"kind" json:"kind"`
	Host     string `yaml:"host" json:"host"`
	Port     int    `yaml:"port" json:"port"`
	Database string `yaml:"database" json:"database"`
	User     string `yaml:"user" json:"user"`
	TLS      bool   `yaml:"tls" json:"tls"`
	// ReadOnlyUser is an optional second user without write rights (on S3 the ID of a read-only access key). AI access
	// connects as this user; its password (S3: the secret key) is stored under ReadOnlyUserSecretID.
	ReadOnlyUser string `yaml:"read_only_user,omitempty" json:"readOnlyUser,omitempty"`
	// Protocol is ClickHouse-only: "native" (default) or "http".
	Protocol string `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	ReadOnly bool   `yaml:"-" json:"readOnly"` // read from YAML by internal/profiles (defaults to Prod)
	Prod     bool   `yaml:"prod" json:"prod"`
	Color    string `yaml:"color,omitempty" json:"color,omitempty"`
	// Environment is the sidebar section for a non-prod profile: "dev", "local", or empty (guess from the host).
	Environment string `yaml:"environment,omitempty" json:"environment,omitempty"`
	// Region and AWSProfile are S3-only: the bucket's region ("" = find out) and the named AWS profile ("" = the default chain).
	Region     string `yaml:"region,omitempty" json:"region,omitempty"`
	AWSProfile string `yaml:"aws_profile,omitempty" json:"awsProfile,omitempty"`
	// Engine is S3-only: "" runs statements in DuckDB, "dbpad" in dbpad's own experimental engine.
	Engine string `yaml:"engine,omitempty" json:"engine,omitempty"`
	// Origin is where the profile came from: "shared" or "personal".
	Origin string `yaml:"-" json:"origin"`
}

// ReadOnlyUserSecretID is the keychain entry for the password of a profile's ReadOnlyUser.
func ReadOnlyUserSecretID(profileID string) string { return profileID + ":read-only" }

// Source is an open connection to one profile (and, for SQL kinds, one database).
type Source interface {
	Kind() Kind
	Capabilities() []Capability
	Close() error
}

// VersionedSource is optionally implemented by sources that know their
// server version and whether dbpad supports it (ClickHouse: 25.8 only).
type VersionedSource interface {
	ServerVersion() string
	VersionSupported() bool
}

// WriteRightsSource is optionally implemented by sources whose server can say what the connected user may change.
type WriteRightsSource interface {
	// WriteRights names each thing the user may change, for the user to read; empty without an error = it can only read.
	// An error may come with rights: those were found before, or beside, what could not be checked.
	WriteRights(ctx context.Context) ([]string, error)
}

// Opener opens a source for a profile. databaseOverride, when non-empty,
// replaces the profile's default database.
type Opener func(ctx context.Context, profile Profile, password string, databaseOverride string) (Source, error)

// Column describes one result column.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// SourceTableOID and SourceColumnNumber say which table column a result
	// column comes from (Postgres only; omitted for computed columns).
	SourceTableOID     uint32 `json:"sourceTableOid,omitempty"`
	SourceColumnNumber int16  `json:"sourceColumnNumber,omitempty"`
}

// QueryRequest is one statement to run.
type QueryRequest struct {
	QueryID string
	SQL     string
	// RowCap is the most rows returned; 0 means DefaultRowCap.
	RowCap int
	// Params are bound by name; never interpolated into SQL text.
	Params map[string]any
	// Guard, when set, runs the statement under the rules for model-written SQL (see QueryGuard).
	Guard *QueryGuard
}

// DefaultRowCap applies when a request leaves RowCap at zero.
const DefaultRowCap = 1000

// ResultSink receives a result as it streams. Columns is called once, before
// any Rows call, and only for statements that return a result set.
type ResultSink interface {
	Columns(columns []Column) error
	Rows(rowBatch [][]any) error
}

// QuerySummary describes a finished statement.
type QuerySummary struct {
	HasResultSet bool          `json:"hasResultSet"`
	RowsReturned int           `json:"rowsReturned"`
	RowsAffected int64         `json:"rowsAffected"`
	Truncated    bool          `json:"truncated"`
	Duration     time.Duration `json:"duration"`
	// InTransaction reports that the session is inside an open transaction
	// (also a failed one) after the statement. Always false for ClickHouse.
	InTransaction bool `json:"inTransaction"`
}

// SQLSource is implemented by kinds with the sql capability. Statements run
// in sessions: one dedicated server connection per editor tab, so
// transactions, SET and temporary tables carry over between statements.
type SQLSource interface {
	Source
	OpenSession(ctx context.Context) (SQLSession, error)
}

// SQLSession is one dedicated connection. It runs one statement at a time.
type SQLSession interface {
	// Query runs one statement and streams its result to sink. Hitting the
	// row cap stops the statement without breaking the session.
	Query(ctx context.Context, request QueryRequest, sink ResultSink) (QuerySummary, error)
	// Cancel asks the server to stop the statement running in this session,
	// keeping the session (and any open transaction) alive.
	Cancel(ctx context.Context) error
	Close() error
}

// RowBatchSize is how many rows a source sends to a sink per Rows call.
const RowBatchSize = 500
