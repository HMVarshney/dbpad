package aitools

import (
	"context"
	"errors"
	"strings"

	"dbpad/internal/core"
)

// ConnectionInfo is a connection AI tools may use. It names no host or user.
type ConnectionInfo struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Kind            core.Kind `json:"kind"`
	DefaultDatabase string    `json:"defaultDatabase,omitempty"`
	Production      bool      `json:"production"`
}

// ConnectionList is the answer to Connections.
type ConnectionList struct {
	Connections []ConnectionInfo `json:"connections"`
}

// Connections lists the connections opened to AI tools.
func (service *Service) Connections(context.Context) (ConnectionList, error) {
	service.accessMutex.Lock()
	defer service.accessMutex.Unlock()
	openedProfiles, err := service.openedProfiles()
	if err != nil {
		return ConnectionList{}, err
	}
	list := ConnectionList{Connections: make([]ConnectionInfo, len(openedProfiles))}
	for index, profile := range openedProfiles {
		list.Connections[index] = ConnectionInfo{ID: profile.ID, Name: profile.Name, Kind: profile.Kind, DefaultDatabase: profile.Database, Production: profile.Prod}
	}
	return list, nil
}

// schemaSource opens the connection's catalog; release must be called when done with it.
func (service *Service) schemaSource(ctx context.Context, connection string, database string) (source core.SchemaSource, profile core.Profile, release func(), err error) {
	profile, release, err = service.use(ctx, connection, core.KindPostgres, core.KindClickHouse)
	if err != nil {
		return nil, core.Profile{}, nil, err
	}
	if source, err = service.manager.SchemaSource(ctx, profile.ID, database); err != nil {
		release()
		return nil, core.Profile{}, nil, err
	}
	return source, profile, release, nil
}

// DatabasesInput names a connection.
type DatabasesInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
}

// DatabaseList is the answer to Databases.
type DatabaseList struct {
	Databases []string `json:"databases"`
	// KeyCounts is set for Redis, which lists only the databases that hold keys.
	KeyCounts map[string]int64 `json:"keyCounts,omitempty"`
}

// Databases lists the databases of a connection.
func (service *Service) Databases(ctx context.Context, input DatabasesInput) (DatabaseList, error) {
	profile, release, err := service.use(ctx, input.Connection, core.KindPostgres, core.KindClickHouse, core.KindRedis)
	if err != nil {
		return DatabaseList{}, err
	}
	defer release()
	if profile.Kind == core.KindRedis {
		return service.redisDatabases(ctx, profile)
	}
	source, err := service.manager.SchemaSource(ctx, profile.ID, "")
	if err != nil {
		return DatabaseList{}, err
	}
	databases, err := source.ListDatabases(ctx, false)
	if err != nil {
		return DatabaseList{}, err
	}
	list := DatabaseList{Databases: make([]string, len(databases))}
	for index, database := range databases {
		list.Databases[index] = database.Name
	}
	return list, nil
}

// TablesInput scopes Tables to one database (and, on Postgres, one schema).
type TablesInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Database   string `json:"database,omitempty" jsonschema:"database to list; empty = the connection's default"`
	Schema     string `json:"schema,omitempty" jsonschema:"Postgres schema to list; empty = list the schemas instead. Ignored for ClickHouse"`
	Search     string `json:"search,omitempty" jsonschema:"only tables whose name contains this text"`
}

// TableInfo is one table or view.
type TableInfo struct {
	Name          string          `json:"name"`
	Kind          core.ObjectKind `json:"kind"`
	Comment       string          `json:"comment,omitempty"`
	Engine        string          `json:"engine,omitempty"`
	EstimatedRows *int64          `json:"estimatedRows,omitempty"`
}

// TableList is the answer to Tables.
type TableList struct {
	// Schemas is set when a Postgres schema still has to be chosen.
	Schemas []string    `json:"schemas,omitempty"`
	Tables  []TableInfo `json:"tables"`
	// Incomplete says that there are more tables than listed.
	Incomplete string `json:"incomplete,omitempty"`
}

// Tables lists tables and views, always within one database: a server-wide listing is slow on large servers.
func (service *Service) Tables(ctx context.Context, input TablesInput) (TableList, error) {
	source, profile, release, err := service.schemaSource(ctx, input.Connection, input.Database)
	if err != nil {
		return TableList{}, err
	}
	defer release()
	list := TableList{Tables: []TableInfo{}}
	if profile.Kind == core.KindPostgres && input.Schema == "" {
		schemas, err := source.ListSchemas(ctx, false)
		if err != nil {
			return TableList{}, err
		}
		for _, schema := range schemas {
			list.Schemas = append(list.Schemas, schema.Name)
		}
		return list, nil
	}
	request := core.ObjectsRequest{Database: input.Database, Limit: core.ListingObjectLimit}
	if request.Database == "" {
		request.Database = profile.Database
	}
	if profile.Kind == core.KindPostgres {
		request.Schema = input.Schema
	} else if request.Database == "" {
		return TableList{}, errors.New("name a database (see list_databases)")
	} else {
		// a database can have more tables than a whole listing holds, so the server searches
		request.NameContains, request.Limit = input.Search, maxTables
	}
	objects, err := source.ListObjects(ctx, request)
	if err != nil {
		return TableList{}, err
	}
	searchText := strings.ToLower(input.Search)
	for _, node := range objects.Schemas {
		for _, object := range node.Objects {
			if !isTableLike(object.Kind) || !strings.Contains(strings.ToLower(object.Name), searchText) {
				continue
			}
			if len(list.Tables) == maxTables {
				list.Incomplete = "there are more tables; use search"
				return list, nil
			}
			list.Tables = append(list.Tables, TableInfo{Name: object.Name, Kind: object.Kind, Comment: object.Comment, Engine: object.Engine, EstimatedRows: object.EstimatedRows})
		}
	}
	if objects.Truncated && profile.Kind == core.KindClickHouse {
		list.Incomplete = "there are more tables; use search"
	} else if objects.Truncated {
		list.Incomplete = "the database has too many tables to search them all"
	}
	return list, nil
}

func isTableLike(kind core.ObjectKind) bool {
	switch kind {
	case core.ObjectTable, core.ObjectPartitionedTable, core.ObjectView, core.ObjectMaterializedView, core.ObjectForeignTable, core.ObjectDictionary:
		return true
	}
	return false
}

// TableInput names one table.
type TableInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Database   string `json:"database,omitempty" jsonschema:"database of the table; empty = the connection's default"`
	Schema     string `json:"schema,omitempty" jsonschema:"Postgres schema; empty = public. Ignored for ClickHouse"`
	Table      string `json:"table" jsonschema:"table or view name, without quotes"`
}

// DescribeTable returns the columns, keys, indexes and storage of a table or view.
func (service *Service) DescribeTable(ctx context.Context, input TableInput) (core.ObjectDescription, error) {
	source, profile, release, err := service.schemaSource(ctx, input.Connection, input.Database)
	if err != nil {
		return core.ObjectDescription{}, err
	}
	defer release()
	reference := core.ObjectRef{Database: input.Database, Name: input.Table, Kind: core.ObjectTable}
	if reference.Database == "" {
		reference.Database = profile.Database
	}
	if profile.Kind == core.KindPostgres {
		reference.Schema = input.Schema
		if reference.Schema == "" {
			reference.Schema = "public"
		}
	}
	return source.DescribeObject(ctx, reference)
}
