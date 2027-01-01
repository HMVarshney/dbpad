package ch

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"dbpad/internal/core"
)

const explorerStatementSeconds = 15

var _ core.SchemaSource = (*Source)(nil)

// systemDatabases are hidden unless includeSystem is set.
const systemDatabasesList = `('system', 'INFORMATION_SCHEMA', 'information_schema')`

// Engines of views; MaterializedView and Dictionary have their own kinds.
const viewEnginesList = `('View', 'LiveView', 'WindowView')`

// isAccessDenied reports whether the server refused a statement for missing rights. The HTTP protocol gives the
// server's error only as text.
func isAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	const accessDeniedCode = 497
	var serverException *clickhouse.Exception
	if errors.As(err, &serverException) {
		return serverException.Code == accessDeniedCode
	}
	return strings.Contains(err.Error(), fmt.Sprintf("code: %d,", accessDeniedCode))
}

// explorerContext scopes a metadata query: read-only (readonly=2, unless the
// profile already is) with a statement timeout, on the source's shared pool,
// never on a tab session. Parameters must not have the name of a server setting
// (limit, offset): over the native protocol the server then rejects the statement. Listing queries select only cheap system.tables
// columns (database, name, engine, comment): total_rows, total_bytes and
// create_table_query force per-table work on servers with very many tables.
func (source *Source) explorerContext(ctx context.Context, parameters map[string]string, maxSeconds int) context.Context {
	settings := clickhouse.Settings{"max_execution_time": maxSeconds}
	if !source.readOnly {
		settings["readonly"] = 2
	}
	return clickhouse.Context(ctx, clickhouse.WithSettings(settings), clickhouse.WithParameters(parameters))
}

func objectKindOfEngine(engine string) core.ObjectKind {
	switch engine {
	case "View", "LiveView", "WindowView":
		return core.ObjectView
	case "MaterializedView":
		return core.ObjectMaterializedView
	case "Dictionary":
		return core.ObjectDictionary
	}
	return core.ObjectTable
}

// ListDatabases returns the databases of the server.
func (source *Source) ListDatabases(ctx context.Context, includeSystem bool) ([]core.DatabaseInfo, error) {
	statement := `select name from system.databases where {includeSystem:Bool} or name not in ` + systemDatabasesList + ` order by name`
	rows, err := source.connection.Query(source.explorerContext(ctx, map[string]string{"includeSystem": strconv.FormatBool(includeSystem)}, explorerStatementSeconds), statement)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	databases := []core.DatabaseInfo{}
	for rows.Next() {
		var databaseName string
		if err := rows.Scan(&databaseName); err != nil {
			return nil, err
		}
		databases = append(databases, core.DatabaseInfo{Name: databaseName, IsDefault: databaseName == source.options.Auth.Database})
	}
	return databases, rows.Err()
}

// ListSchemas returns the databases as schemas (no per-kind counts: that would
// touch every table of the server).
func (source *Source) ListSchemas(ctx context.Context, includeSystem bool) ([]core.SchemaSummary, error) {
	statement := `select name, comment from system.databases where {includeSystem:Bool} or name not in ` + systemDatabasesList + ` order by name`
	rows, err := source.connection.Query(source.explorerContext(ctx, map[string]string{"includeSystem": strconv.FormatBool(includeSystem)}, explorerStatementSeconds), statement)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	summaries := []core.SchemaSummary{}
	for rows.Next() {
		var summary core.SchemaSummary
		if err := rows.Scan(&summary.Name, &summary.Comment); err != nil {
			return nil, err
		}
		summaries = append(summaries, summary)
	}
	return summaries, rows.Err()
}

// ListObjects returns the tables, views and dictionaries of one database
// (required) plus the server's user-defined functions in a global node.
func (source *Source) ListObjects(ctx context.Context, request core.ObjectsRequest) (core.ObjectsResult, error) {
	database := request.Database
	if database == "" {
		database = request.Schema
	}
	if database == "" {
		return core.ObjectsResult{}, fmt.Errorf("%w: database is required for ClickHouse", core.ErrScopeRequired)
	}
	limit := request.Limit
	if limit <= 0 {
		limit = core.DefaultObjectLimit
	}
	node := core.SchemaNode{Name: database, Objects: []core.SchemaObject{}}
	parameters := map[string]string{"database": database, "rowLimit": strconv.Itoa(limit + 1), "includeSystem": strconv.FormatBool(request.IncludeSystem),
		"nameContains": request.NameContains}

	databaseRows, err := source.connection.Query(source.explorerContext(ctx, parameters, explorerStatementSeconds),
		`select comment from system.databases where name = {database:String}`)
	if err != nil {
		return core.ObjectsResult{}, err
	}
	databaseFound := false
	for databaseRows.Next() {
		databaseFound = true
		if err := databaseRows.Scan(&node.Comment); err != nil {
			databaseRows.Close()
			return core.ObjectsResult{}, err
		}
	}
	databaseRows.Close()
	if err := databaseRows.Err(); err != nil {
		return core.ObjectsResult{}, err
	}
	if !databaseFound {
		return core.ObjectsResult{}, fmt.Errorf("%w: database %s", core.ErrObjectNotFound, database)
	}

	tableRows, err := source.connection.Query(source.explorerContext(ctx, parameters, explorerStatementSeconds),
		`select name, engine, comment from system.tables
		where database = {database:String} and not is_temporary and ({includeSystem:Bool} or not startsWith(name, '.inner'))
		and ({nameContains:String} = '' or positionCaseInsensitiveUTF8(name, {nameContains:String}) > 0)
		order by name limit {rowLimit:UInt64}`)
	if err != nil {
		return core.ObjectsResult{}, err
	}
	defer tableRows.Close()
	for tableRows.Next() {
		var object core.SchemaObject
		if err := tableRows.Scan(&object.Name, &object.Engine, &object.Comment); err != nil {
			return core.ObjectsResult{}, err
		}
		object.Kind = objectKindOfEngine(object.Engine)
		node.Objects = append(node.Objects, object)
	}
	if err := tableRows.Err(); err != nil {
		return core.ObjectsResult{}, err
	}
	truncated := false
	if len(node.Objects) > limit {
		node.Objects = node.Objects[:limit]
		truncated = true
	}

	functionNames, err := source.userDefinedFunctionNames(ctx, "")
	if err != nil {
		return core.ObjectsResult{}, err
	}
	schemas := []core.SchemaNode{node}
	if len(functionNames) > 0 {
		functionNode := core.SchemaNode{Name: "", Global: true, Objects: []core.SchemaObject{}}
		for _, functionName := range functionNames {
			functionNode.Objects = append(functionNode.Objects, core.SchemaObject{Kind: core.ObjectFunction, Name: functionName})
		}
		schemas = append(schemas, functionNode)
	}
	return core.ObjectsResult{Schemas: schemas, Truncated: truncated}, nil
}

// userDefinedFunctionNames lists SQL user-defined functions whose name contains substring.
func (source *Source) userDefinedFunctionNames(ctx context.Context, substring string) ([]string, error) {
	rows, err := source.connection.Query(source.explorerContext(ctx, map[string]string{"name": substring}, explorerStatementSeconds),
		`select name from system.functions where origin = 'SQLUserDefined' and positionCaseInsensitive(name, {name:String}) > 0 order by name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var functionNames []string
	for rows.Next() {
		var functionName string
		if err := rows.Scan(&functionName); err != nil {
			return nil, err
		}
		functionNames = append(functionNames, functionName)
	}
	return functionNames, rows.Err()
}

// kindsCondition turns requested kinds into a predicate on engine. It returns
// ok=false when no requested kind can match a system.tables row.
func kindsCondition(kinds []core.ObjectKind) (condition string, ok bool) {
	if len(kinds) == 0 {
		return "1", true
	}
	var alternatives []string
	for _, kind := range kinds {
		switch kind {
		case core.ObjectTable:
			alternatives = append(alternatives, `engine not in ('View', 'LiveView', 'WindowView', 'MaterializedView', 'Dictionary')`)
		case core.ObjectView:
			alternatives = append(alternatives, `engine in `+viewEnginesList)
		case core.ObjectMaterializedView:
			alternatives = append(alternatives, `engine = 'MaterializedView'`)
		case core.ObjectDictionary:
			alternatives = append(alternatives, `engine = 'Dictionary'`)
		}
	}
	if len(alternatives) == 0 {
		return "", false
	}
	return "(" + strings.Join(alternatives, " or ") + ")", true
}

// Search finds tables, views, dictionaries and user-defined functions by name
// in one query over system.tables (all databases, or the given one).
func (source *Source) Search(ctx context.Context, request core.SearchRequest) (core.SearchResult, error) {
	limit := request.Limit
	if limit <= 0 {
		limit = core.DefaultSearchLimit
	}
	schemaPart, namePart := "", request.Query
	if dotIndex := strings.Index(request.Query, "."); dotIndex >= 0 {
		schemaPart, namePart = request.Query[:dotIndex], request.Query[dotIndex+1:]
	}
	if request.Database == "" {
		// A server-wide system.tables query is very slow with ~200,000 tables;
		// the manager answers unscoped searches from the name index instead.
		return core.SearchResult{}, fmt.Errorf("%w: database is required to search ClickHouse directly", core.ErrScopeRequired)
	}
	searchCtx, cancelSearch := context.WithTimeout(ctx, 10*time.Second)
	defer cancelSearch()
	parameters := map[string]string{"name": namePart, "schema": schemaPart, "database": request.Database, "rowLimit": strconv.Itoa(limit + 1)}

	hits := []core.SearchHit{}
	if kindCondition, anyTableKind := kindsCondition(request.Kinds); anyTableKind {
		statement := `select database, name, engine from system.tables
			where positionCaseInsensitive(name, {name:String}) > 0 and not is_temporary and ` + kindCondition
		if schemaPart != "" {
			statement += ` and positionCaseInsensitive(database, {schema:String}) > 0`
		}
		if request.Database != "" {
			statement += ` and database = {database:String}`
		}
		if !request.IncludeSystem {
			statement += ` and database not in ` + systemDatabasesList + ` and not startsWith(name, '.inner')`
		}
		statement += ` order by lowerUTF8(name) = lowerUTF8({name:String}) desc, startsWith(lowerUTF8(name), lowerUTF8({name:String})) desc, length(name), database, name
			limit {rowLimit:UInt64}`
		rows, err := source.connection.Query(source.explorerContext(searchCtx, parameters, 10), statement)
		if err != nil {
			return core.SearchResult{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var hit core.SearchHit
			var engine string
			if err := rows.Scan(&hit.Schema, &hit.Name, &engine); err != nil {
				return core.SearchResult{}, err
			}
			hit.Database = hit.Schema
			hit.Kind = objectKindOfEngine(engine)
			hits = append(hits, hit)
		}
		if err := rows.Err(); err != nil {
			return core.SearchResult{}, err
		}
	}
	wantsFunctions := len(request.Kinds) == 0
	for _, kind := range request.Kinds {
		wantsFunctions = wantsFunctions || kind == core.ObjectFunction
	}
	if wantsFunctions && request.Database == "" && schemaPart == "" {
		functionNames, err := source.userDefinedFunctionNames(searchCtx, namePart)
		if err != nil {
			return core.SearchResult{}, err
		}
		for _, functionName := range functionNames {
			hits = append(hits, core.SearchHit{Kind: core.ObjectFunction, Name: functionName})
		}
	}

	lowerQuery := strings.ToLower(namePart)
	matchRank := func(hit core.SearchHit) int {
		lowerName := strings.ToLower(hit.Name)
		switch {
		case lowerName == lowerQuery:
			return 0
		case strings.HasPrefix(lowerName, lowerQuery):
			return 1
		}
		return 2
	}
	sort.SliceStable(hits, func(left int, right int) bool {
		leftRank, rightRank := matchRank(hits[left]), matchRank(hits[right])
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		if len(hits[left].Name) != len(hits[right].Name) {
			return len(hits[left].Name) < len(hits[right].Name)
		}
		if hits[left].Schema != hits[right].Schema {
			return hits[left].Schema < hits[right].Schema
		}
		return hits[left].Name < hits[right].Name
	})
	result := core.SearchResult{Results: hits}
	if len(hits) > limit {
		result.Results = hits[:limit]
		result.Truncated = true
	}
	return result, nil
}

func int64Pointer(value *uint64) *int64 {
	if value == nil {
		return nil
	}
	converted := int64(*value)
	return &converted
}

func refDatabase(ref core.ObjectRef) string {
	if ref.Schema != "" {
		return ref.Schema
	}
	return ref.Database
}

// ttlOf extracts the table TTL clause from engine_full.
func ttlOf(engineFull string) string {
	_, afterTTL, found := strings.Cut(engineFull, " TTL ")
	if !found {
		return ""
	}
	beforeSettings, _, _ := strings.Cut(afterTTL, " SETTINGS ")
	return strings.TrimSpace(beforeSettings)
}

func isNullableType(typeName string) bool {
	return strings.HasPrefix(typeName, "Nullable(") || strings.HasPrefix(typeName, "LowCardinality(Nullable(")
}

// DescribeObject returns columns, keys, skipping indexes and storage details
// of one table, view, materialized view or dictionary.
func (source *Source) DescribeObject(ctx context.Context, ref core.ObjectRef) (core.ObjectDescription, error) {
	switch ref.Kind {
	case core.ObjectTable, core.ObjectView, core.ObjectMaterializedView, core.ObjectDictionary:
	default:
		return core.ObjectDescription{}, fmt.Errorf("%w: describe %s", core.ErrUnsupportedObjectKind, ref.Kind)
	}
	database := refDatabase(ref)
	parameters := map[string]string{"database": database, "name": ref.Name}
	description := core.ObjectDescription{Kind: ref.Kind, Schema: database, Name: ref.Name,
		Columns: []core.ColumnDescription{}, Indexes: []core.IndexDescription{}, Constraints: []core.ConstraintDescription{},
		Triggers: []core.TriggerDescription{}, ForeignKeys: []core.ForeignKeyDescription{}}

	tableRows, err := source.connection.Query(source.explorerContext(ctx, parameters, explorerStatementSeconds),
		`select engine, partition_key, sorting_key, primary_key, sampling_key, engine_full, comment, total_rows, total_bytes
		from system.tables where database = {database:String} and name = {name:String}`)
	if err != nil {
		return description, err
	}
	found := false
	engineDescription := core.EngineDescription{}
	for tableRows.Next() {
		found = true
		var engineFull string
		var totalRows, totalBytes *uint64
		if err := tableRows.Scan(&engineDescription.Engine, &engineDescription.PartitionKey, &engineDescription.SortingKey, &engineDescription.PrimaryKey,
			&engineDescription.SamplingKey, &engineFull, &description.Comment, &totalRows, &totalBytes); err != nil {
			tableRows.Close()
			return description, err
		}
		engineDescription.TTL = ttlOf(engineFull)
		engineDescription.TotalRows, engineDescription.TotalBytes = int64Pointer(totalRows), int64Pointer(totalBytes)
	}
	tableRows.Close()
	if err := tableRows.Err(); err != nil {
		return description, err
	}
	if !found {
		return description, fmt.Errorf("%w: %s.%s", core.ErrObjectNotFound, database, ref.Name)
	}
	description.Engine = &engineDescription

	columnRows, err := source.connection.Query(source.explorerContext(ctx, parameters, explorerStatementSeconds),
		`select name, type, default_kind, default_expression, comment, position, is_in_primary_key, is_in_sorting_key, is_in_partition_key
		from system.columns where database = {database:String} and table = {name:String} order by position`)
	if err != nil {
		return description, err
	}
	for columnRows.Next() {
		var column core.ColumnDescription
		var position uint64
		var isPrimary, isSorting, isPartition uint8
		if err := columnRows.Scan(&column.Name, &column.Type, &column.DefaultKind, &column.Default, &column.Comment, &position, &isPrimary, &isSorting, &isPartition); err != nil {
			columnRows.Close()
			return description, err
		}
		column.Ordinal = int(position)
		column.Nullable = isNullableType(column.Type)
		column.IsPrimaryKey, column.IsSortingKey, column.IsPartitionKey = isPrimary != 0, isSorting != 0, isPartition != 0
		description.Columns = append(description.Columns, column)
	}
	columnRows.Close()
	if err := columnRows.Err(); err != nil {
		return description, err
	}

	indexRows, err := source.connection.Query(source.explorerContext(ctx, parameters, explorerStatementSeconds),
		`select name, type_full, expr, granularity from system.data_skipping_indices where database = {database:String} and table = {name:String} order by name`)
	if isAccessDenied(err) {
		// a user with SELECT on its own tables only: the columns are still worth showing
		return description, nil
	}
	if err != nil {
		return description, err
	}
	defer indexRows.Close()
	for indexRows.Next() {
		var index core.IndexDescription
		var typeFull, expression string
		var granularity uint64
		if err := indexRows.Scan(&index.Name, &typeFull, &expression, &granularity); err != nil {
			return description, err
		}
		index.Definition = fmt.Sprintf("%s TYPE %s GRANULARITY %d", expression, typeFull, granularity)
		description.Indexes = append(description.Indexes, index)
	}
	return description, indexRows.Err()
}

// ObjectDefinition returns the CREATE statement the server stores.
func (source *Source) ObjectDefinition(ctx context.Context, ref core.ObjectRef) (core.ObjectDefinition, error) {
	var statement string
	parameters := map[string]string{"name": ref.Name}
	switch ref.Kind {
	case core.ObjectTable, core.ObjectView, core.ObjectMaterializedView, core.ObjectDictionary:
		statement = `select create_table_query from system.tables where database = {database:String} and name = {name:String}`
		parameters["database"] = refDatabase(ref)
	case core.ObjectFunction:
		statement = `select create_query from system.functions where name = {name:String} and origin = 'SQLUserDefined'`
	default:
		return core.ObjectDefinition{}, fmt.Errorf("%w: definition of %s", core.ErrUnsupportedObjectKind, ref.Kind)
	}
	rows, err := source.connection.Query(source.explorerContext(ctx, parameters, explorerStatementSeconds), statement)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return core.ObjectDefinition{}, err
		}
		return core.ObjectDefinition{}, fmt.Errorf("%w: %s", core.ErrObjectNotFound, ref.Name)
	}
	if err := rows.Scan(&statement); err != nil {
		return core.ObjectDefinition{}, err
	}
	return core.ObjectDefinition{SQL: statement}, nil
}
