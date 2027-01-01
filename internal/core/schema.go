package core

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ObjectKind is the kind of a database object in the explorer tree.
type ObjectKind string

const (
	ObjectTable            ObjectKind = "table"
	ObjectPartitionedTable ObjectKind = "partitioned_table"
	ObjectPartition        ObjectKind = "partition"
	ObjectView             ObjectKind = "view"
	ObjectMaterializedView ObjectKind = "materialized_view"
	ObjectForeignTable     ObjectKind = "foreign_table"
	ObjectSequence         ObjectKind = "sequence"
	ObjectFunction         ObjectKind = "function"
	ObjectProcedure        ObjectKind = "procedure"
	ObjectAggregate        ObjectKind = "aggregate"
	ObjectTriggerFunction  ObjectKind = "trigger_function"
	ObjectType             ObjectKind = "type"
	ObjectDictionary       ObjectKind = "dictionary"
)

// AllObjectKinds lists every kind, for validating request parameters.
var AllObjectKinds = []ObjectKind{
	ObjectTable, ObjectPartitionedTable, ObjectPartition, ObjectView, ObjectMaterializedView, ObjectForeignTable,
	ObjectSequence, ObjectFunction, ObjectProcedure, ObjectAggregate, ObjectTriggerFunction, ObjectType, ObjectDictionary,
}

// DefaultObjectLimit and DefaultSearchLimit apply when a request leaves Limit at zero.
const (
	DefaultObjectLimit = 5000
	// ListingObjectLimit is how many objects the manager reads and caches per listing unless a request asks for more.
	ListingObjectLimit = 20000
	// MaxObjectLimit is the most a request can ask for (the explorer's "load all").
	MaxObjectLimit     = 200000
	DefaultSearchLimit = 200
)

var (
	// ErrUnsupportedObjectKind is returned when describe/definition does not
	// exist for a kind (for example, describing a function).
	ErrUnsupportedObjectKind = errors.New("not available for this kind of object")
	// ErrObjectNotFound is returned when the referenced object does not exist.
	ErrObjectNotFound = errors.New("object not found")
	// ErrSchemaNotSupported is returned for profiles whose source has no explorer.
	ErrSchemaNotSupported = errors.New("this connection does not support the object explorer")
	// ErrScopeRequired is returned when a listing is not scoped tightly enough
	// (ClickHouse needs a database, Postgres a schema).
	ErrScopeRequired = errors.New("scope required")
)

// DatabaseInfo is one database of a server.
type DatabaseInfo struct {
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
}

// SchemaSummary is a Postgres schema (or ClickHouse database) with the number
// of objects per kind (Postgres only), without loading the objects.
type SchemaSummary struct {
	Name    string             `json:"name"`
	Comment string             `json:"comment,omitempty"`
	Counts  map[ObjectKind]int `json:"counts,omitempty"`
}

// ObjectsRequest scopes ListObjects.
type ObjectsRequest struct {
	// Database scopes ClickHouse (required). Postgres sources are bound to one
	// database already and ignore it.
	Database string
	// Schema scopes Postgres (required).
	Schema        string
	IncludeSystem bool
	// NameContains, on ClickHouse only, lets the server pick the tables whose name contains it, in any case. Such a result
	// is not a whole listing and must not be cached.
	NameContains string
	// Limit is the most objects returned; 0 means DefaultObjectLimit.
	Limit int
}

// SchemaObject is one entry of the explorer tree.
type SchemaObject struct {
	Kind          ObjectKind `json:"kind"`
	Name          string     `json:"name"`
	Comment       string     `json:"comment,omitempty"`
	Owner         string     `json:"owner,omitempty"`
	EstimatedRows *int64     `json:"estimatedRows,omitempty"`
	TotalBytes    *int64     `json:"totalBytes,omitempty"`
	Engine        string     `json:"engine,omitempty"`
	// Parent (and ParentSchema) name the partitioned table of a partition.
	Parent       string `json:"parent,omitempty"`
	ParentSchema string `json:"parentSchema,omitempty"`
	// Arguments is the identity argument list of a routine; Returns its return type.
	Arguments string `json:"arguments,omitempty"`
	Returns   string `json:"returns,omitempty"`
}

// SchemaNode is a Postgres schema or a ClickHouse database.
type SchemaNode struct {
	Name    string `json:"name"`
	Comment string `json:"comment,omitempty"`
	// Global marks a node whose objects do not belong to a database
	// (ClickHouse user-defined functions); its Name is empty.
	Global  bool           `json:"global,omitempty"`
	Objects []SchemaObject `json:"objects"`
}

// ObjectsResult is the answer to ListObjects.
type ObjectsResult struct {
	Schemas []SchemaNode `json:"schemas"`
	// Truncated is true when more than the limit existed and the rest was cut.
	Truncated bool `json:"truncated"`
	// CachedAt is when the listing was read from the server (set by the manager).
	CachedAt time.Time `json:"cachedAt"`
}

// DatabasesResult is the answer to Manager.Databases.
type DatabasesResult struct {
	Databases []DatabaseInfo `json:"databases"`
	CachedAt  time.Time      `json:"cachedAt"`
}

// SchemasResult is the answer to Manager.Schemas.
type SchemasResult struct {
	Schemas  []SchemaSummary `json:"schemas"`
	CachedAt time.Time       `json:"cachedAt"`
}

// SearchRequest is a name search. Query matches case-insensitively as a
// substring of the object name; "schema.name" also constrains the schema.
type SearchRequest struct {
	// Database narrows the search to one database. ClickHouse: it must lie
	// inside Scope; with no Scope it is the scope.
	Database string
	// Scope (ClickHouse): the databases the search covers and, if they have no
	// saved index slice, builds. Never empty for ClickHouse (ErrIndexScopeRequired).
	Scope         IndexScope
	Query         string
	Kinds         []ObjectKind
	IncludeSystem bool
	// SavedOnly (ClickHouse) searches the saved names and never reads missing ones from the server.
	SavedOnly bool
	// Limit is the most results returned; 0 means DefaultSearchLimit.
	Limit int
}

// SearchHit is one search result.
type SearchHit struct {
	Database  string     `json:"database"`
	Schema    string     `json:"schema"`
	Kind      ObjectKind `json:"kind"`
	Name      string     `json:"name"`
	Parent    string     `json:"parent,omitempty"`
	Arguments string     `json:"arguments,omitempty"`
}

// SearchResult is the answer to Search.
type SearchResult struct {
	// MissingDatabases is set for a SavedOnly search: how many requested databases have no saved names.
	MissingDatabases int         `json:"missingDatabases,omitempty"`
	Results          []SearchHit `json:"results"`
	Truncated        bool        `json:"truncated"`
	// Name-index searches (ClickHouse) also report the index: IndexState is
	// "ready", "building" (results come from a partial index) or "none".
	IndexState string         `json:"indexState,omitempty"`
	IndexedAt  *time.Time     `json:"indexedAt,omitempty"`
	Progress   *IndexProgress `json:"progress,omitempty"`
	IndexError string         `json:"indexError,omitempty"`
}

// ObjectRef identifies one object for describe and definition.
type ObjectRef struct {
	Database string
	Schema   string
	Name     string
	Kind     ObjectKind
	// Arguments is the identity argument list (routines only).
	Arguments string
}

// ColumnDescription is one column of a table or view.
type ColumnDescription struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Nullable     bool   `json:"nullable"`
	Default      string `json:"default,omitempty"`
	DefaultKind  string `json:"defaultKind,omitempty"` // ClickHouse: DEFAULT, MATERIALIZED, ALIAS, EPHEMERAL
	Comment      string `json:"comment,omitempty"`
	Ordinal      int    `json:"ordinal"`
	IsPrimaryKey bool   `json:"isPrimaryKey"`
	// Generated is "stored" or "virtual"; Identity is "always" or "by_default" (Postgres).
	Generated string `json:"generated,omitempty"`
	Identity  string `json:"identity,omitempty"`
	// ClickHouse only.
	IsSortingKey   bool `json:"isSortingKey,omitempty"`
	IsPartitionKey bool `json:"isPartitionKey,omitempty"`
}

// IndexDescription is one index (Postgres) or data-skipping index (ClickHouse).
type IndexDescription struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
	Unique     bool   `json:"unique"`
	Primary    bool   `json:"primary"`
	// BacksConstraint is true when a primary key/unique/exclusion constraint owns the index.
	BacksConstraint bool `json:"backsConstraint"`
}

// ConstraintDescription is one table constraint.
type ConstraintDescription struct {
	Name string `json:"name"`
	// Type is primary_key, foreign_key, unique, check or exclusion.
	Type       string `json:"type"`
	Definition string `json:"definition"`
	Validated  bool   `json:"validated"`
}

// TriggerDescription is one non-internal trigger.
type TriggerDescription struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
	Enabled    bool   `json:"enabled"`
}

// ForeignKeyDescription is one outgoing foreign key.
type ForeignKeyDescription struct {
	Name              string   `json:"name"`
	Columns           []string `json:"columns"`
	ReferencedSchema  string   `json:"referencedSchema"`
	ReferencedTable   string   `json:"referencedTable"`
	ReferencedColumns []string `json:"referencedColumns"`
	OnUpdate          string   `json:"onUpdate"`
	OnDelete          string   `json:"onDelete"`
}

// EngineDescription is ClickHouse table storage information.
type EngineDescription struct {
	Engine       string `json:"engine"`
	PartitionKey string `json:"partitionKey,omitempty"`
	SortingKey   string `json:"sortingKey,omitempty"`
	PrimaryKey   string `json:"primaryKey,omitempty"`
	SamplingKey  string `json:"samplingKey,omitempty"`
	TTL          string `json:"ttl,omitempty"`
	TotalRows    *int64 `json:"totalRows,omitempty"`
	TotalBytes   *int64 `json:"totalBytes,omitempty"`
}

// ObjectDescription is the lazily loaded detail of one table or view.
type ObjectDescription struct {
	Kind        ObjectKind              `json:"kind"`
	Schema      string                  `json:"schema"`
	Name        string                  `json:"name"`
	Comment     string                  `json:"comment,omitempty"`
	Columns     []ColumnDescription     `json:"columns"`
	Indexes     []IndexDescription      `json:"indexes"`
	Constraints []ConstraintDescription `json:"constraints"`
	Triggers    []TriggerDescription    `json:"triggers"`
	ForeignKeys []ForeignKeyDescription `json:"foreignKeys"`
	Engine      *EngineDescription      `json:"engine,omitempty"`
}

// ObjectDefinition is DDL text. Approximate is true when it was reconstructed
// from the catalog rather than stored by the server.
type ObjectDefinition struct {
	SQL         string `json:"sql"`
	Approximate bool   `json:"approximate"`
}

// SchemaSource is implemented by sources with the schema capability. Every
// method uses its own short-lived or small-pooled, read-only connection with a
// statement timeout; none runs on an editor tab's session. Listings are always
// scoped (one schema / one database) and never return storage statistics that
// force per-table work.
type SchemaSource interface {
	Source
	ListDatabases(ctx context.Context, includeSystem bool) ([]DatabaseInfo, error)
	ListSchemas(ctx context.Context, includeSystem bool) ([]SchemaSummary, error)
	ListObjects(ctx context.Context, request ObjectsRequest) (ObjectsResult, error)
	Search(ctx context.Context, request SearchRequest) (SearchResult, error)
	DescribeObject(ctx context.Context, ref ObjectRef) (ObjectDescription, error)
	ObjectDefinition(ctx context.Context, ref ObjectRef) (ObjectDefinition, error)
}

// SchemaSource returns the explorer source for a profile and database.
//
// Postgres binds a connection to one database, so objects of database X come
// from the source opened for X (cached like any other source and closed by
// CloseProfile). ClickHouse reads every database over one connection, so the
// profile's default source serves all and the database is only a filter.
func (manager *Manager) SchemaSource(ctx context.Context, profileID string, database string) (SchemaSource, error) {
	profile, found := manager.profileByID(profileID)
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProfile, profileID)
	}
	sourceDatabase := database
	if profile.Kind != KindPostgres {
		sourceDatabase = ""
	}
	openedSource, err := manager.Source(ctx, profileID, sourceDatabase)
	if err != nil {
		return nil, err
	}
	schemaSource, supported := openedSource.(SchemaSource)
	if !supported {
		return nil, ErrSchemaNotSupported
	}
	return schemaSource, nil
}

// ForeignKeyColumn is one column of a foreign key: its catalog name and attnum.
type ForeignKeyColumn struct {
	Name   string `json:"name"`
	Number int    `json:"number"`
}

// ForeignKeyTable names the table on the other side of a foreign key and the
// columns of the key on it, in key order.
type ForeignKeyTable struct {
	Schema  string   `json:"schema"`
	Table   string   `json:"table"`
	OID     uint32   `json:"oid"`
	Columns []string `json:"columns"`
}

// OutgoingForeignKey is a foreign key of the asked table: Columns are its own
// columns, Target the referenced table.
type OutgoingForeignKey struct {
	ConstraintName string             `json:"constraintName"`
	Columns        []ForeignKeyColumn `json:"columns"`
	Target         ForeignKeyTable    `json:"target"`
}

// IncomingForeignKey is a foreign key of another table that references the
// asked one: Source is the referencing table, Columns the asked table's
// referenced columns.
type IncomingForeignKey struct {
	ConstraintName string             `json:"constraintName"`
	Source         ForeignKeyTable    `json:"source"`
	Columns        []ForeignKeyColumn `json:"columns"`
}

// ForeignKeys are both directions of one table's foreign keys.
type ForeignKeys struct {
	Outgoing []OutgoingForeignKey `json:"outgoing"`
	Incoming []IncomingForeignKey `json:"incoming"`
}

// ForeignKeySource is implemented by sources that have foreign keys
// (Postgres). It uses the explorer's own read-only connection, never a tab
// session.
type ForeignKeySource interface {
	ForeignKeys(ctx context.Context, tableOID uint32) (ForeignKeys, error)
}

// ServerVersionSource is implemented by Postgres sources: the server's
// server_version_num (e.g. 160009), read on the explorer's own connection.
// Dump export and restore compare it with the client tools' versions.
type ServerVersionSource interface {
	ServerVersionNumber(ctx context.Context) (int, error)
}
