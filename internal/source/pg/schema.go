package pg

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
)

// The explorer opens its own short-lived connection per request, read-only
// and with a statement timeout, so it never touches an editor tab's session
// (its transaction, SET values and temporary tables).
const (
	explorerStatementTimeout = 15 * time.Second
	explorerSearchTimeout    = 10 * time.Second
)

var _ core.SchemaSource = (*Source)(nil)

func (source *Source) explorerConnection(ctx context.Context) (*pgx.Conn, error) {
	connectionConfig := source.connectionConfig.Copy()
	connectionConfig.RuntimeParams["default_transaction_read_only"] = "on"
	connectionConfig.RuntimeParams["statement_timeout"] = fmt.Sprint(explorerStatementTimeout.Milliseconds())
	connectionConfig.RuntimeParams["application_name"] = "dbpad-explorer"
	return pgx.ConnectConfig(ctx, connectionConfig)
}

// withExplorerConnection runs use on a fresh explorer connection and closes it.
func (source *Source) withExplorerConnection(ctx context.Context, timeout time.Duration, use func(ctx context.Context, connection *pgx.Conn) error) error {
	ctx, cancelTimeout := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancelTimeout()
	connection, err := source.explorerConnection(ctx)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelClose()
		_ = connection.Close(closeCtx)
	}()
	return use(ctx, connection)
}

// ListDatabases returns the databases of the cluster that accept connections.
func (source *Source) ListDatabases(ctx context.Context, includeSystem bool) ([]core.DatabaseInfo, error) {
	databases := []core.DatabaseInfo{}
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		rows, err := connection.Query(ctx, `select datname from pg_database where datallowconn and not datistemplate order by datname`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var databaseName string
			if err := rows.Scan(&databaseName); err != nil {
				return err
			}
			databases = append(databases, core.DatabaseInfo{Name: databaseName, IsDefault: databaseName == source.connectionConfig.Database})
		}
		return rows.Err()
	})
	return databases, err
}

// schemaVisible is the predicate for objects shown by default: no system
// schemas and nothing owned by an extension. $1 is includeSystem. namespace
// and object are table aliases; catalog is the pg_depend class of the object.
func schemaVisible(namespace string, object string, catalog string) string {
	return fmt.Sprintf(`($1::bool or (%[1]s.nspname not in ('pg_catalog', 'information_schema')
		and %[1]s.nspname not like 'pg\_toast%%' and %[1]s.nspname not like 'pg\_temp%%'
		and not exists (select 1 from pg_depend dependency where dependency.classid = '%[3]s'::regclass
			and dependency.objid = %[2]s.oid and dependency.deptype = 'e')))`, namespace, object, catalog)
}

const relationKindCase = `case c.relkind when 'p' then 'partitioned_table' when 'v' then 'view' when 'm' then 'materialized_view'
	when 'f' then 'foreign_table' when 'S' then 'sequence' else case when c.relispartition then 'partition' else 'table' end end`

const routineKindCase = `case when p.prokind = 'p' then 'procedure' when p.prokind = 'a' then 'aggregate'
	when p.prorettype in ('pg_catalog.trigger'::regtype, 'pg_catalog.event_trigger'::regtype) then 'trigger_function' else 'function' end`

const kindOrder = `array_position(array['table','partitioned_table','partition','view','materialized_view','foreign_table','sequence','function','trigger_function','procedure','aggregate','type'], kind)`

// leanObjectsSQL lists every object of the database with only the cheap
// columns (schema_name, kind, name, parent, parent_schema, args). $1 = includeSystem.
func leanObjectsSQL() string {
	return `select n.nspname::text as schema_name, ` + relationKindCase + ` as kind, c.relname::text as name,
			coalesce(parent.relname::text, '') as parent, coalesce(parent_namespace.nspname::text, '') as parent_schema, ''::text as args
		from pg_class c join pg_namespace n on n.oid = c.relnamespace
		left join pg_inherits inheritance on inheritance.inhrelid = c.oid and c.relispartition
		left join pg_class parent on parent.oid = inheritance.inhparent
		left join pg_namespace parent_namespace on parent_namespace.oid = parent.relnamespace
		where c.relkind in ('r', 'p', 'v', 'm', 'f', 'S') and ` + schemaVisible("n", "c", "pg_class") + `
		union all
		select n.nspname::text, ` + routineKindCase + `, p.proname::text, '', '', pg_get_function_identity_arguments(p.oid)
		from pg_proc p join pg_namespace n on n.oid = p.pronamespace
		where p.prokind in ('f', 'p', 'a', 'w') and ` + schemaVisible("n", "p", "pg_proc") + `
		union all
		select n.nspname::text, 'type', t.typname::text, '', '', ''
		from pg_type t join pg_namespace n on n.oid = t.typnamespace
		where (t.typtype in ('e', 'd', 'r') or (t.typtype = 'c' and exists (select 1 from pg_class composite where composite.oid = t.typrelid and composite.relkind = 'c')))
			and ` + schemaVisible("n", "t", "pg_type")
}

// ListSchemas returns the schemas with object counts per kind.
func (source *Source) ListSchemas(ctx context.Context, includeSystem bool) ([]core.SchemaSummary, error) {
	summaries := []core.SchemaSummary{}
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		batch := &pgx.Batch{}
		batch.Queue(`select n.nspname::text, coalesce(obj_description(n.oid, 'pg_namespace'), '') from pg_namespace n
			where ($1::bool or (n.nspname not in ('pg_catalog', 'information_schema') and n.nspname not like 'pg\_toast%' and n.nspname not like 'pg\_temp%'))
			order by 1`, includeSystem)
		batch.Queue(`select schema_name, kind, count(*) from (`+leanObjectsSQL()+`) objects group by 1, 2`, includeSystem)
		results := connection.SendBatch(ctx, batch)
		defer results.Close()
		namespaceRows, err := results.Query()
		if err != nil {
			return err
		}
		summaryIndexBySchema := map[string]int{}
		for namespaceRows.Next() {
			var summary core.SchemaSummary
			if err := namespaceRows.Scan(&summary.Name, &summary.Comment); err != nil {
				namespaceRows.Close()
				return err
			}
			summary.Counts = map[core.ObjectKind]int{}
			summaryIndexBySchema[summary.Name] = len(summaries)
			summaries = append(summaries, summary)
		}
		namespaceRows.Close()
		if err := namespaceRows.Err(); err != nil {
			return err
		}
		countRows, err := results.Query()
		if err != nil {
			return err
		}
		defer countRows.Close()
		for countRows.Next() {
			var schemaName, kind string
			var objectCount int
			if err := countRows.Scan(&schemaName, &kind, &objectCount); err != nil {
				return err
			}
			if index, known := summaryIndexBySchema[schemaName]; known {
				summaries[index].Counts[core.ObjectKind(kind)] = objectCount
			}
		}
		return countRows.Err()
	})
	return summaries, err
}

// ListObjects returns the objects of one schema (required) with owner,
// comment and estimated rows.
func (source *Source) ListObjects(ctx context.Context, request core.ObjectsRequest) (core.ObjectsResult, error) {
	if request.Schema == "" {
		return core.ObjectsResult{}, fmt.Errorf("%w: schema is required for Postgres", core.ErrScopeRequired)
	}
	limit := request.Limit
	if limit <= 0 {
		limit = core.DefaultObjectLimit
	}
	node := core.SchemaNode{Name: request.Schema, Objects: []core.SchemaObject{}}
	truncated := false
	// $1 includeSystem, $2 schema, $3 limit.
	listSQL := `select kind, name, owner, comment, estimated_rows, parent, parent_schema, args, returns from (
		select ` + relationKindCase + ` as kind, c.relname::text as name, pg_get_userbyid(c.relowner)::text as owner,
			coalesce(obj_description(c.oid, 'pg_class'), '') as comment,
			case when c.relkind in ('r', 'p', 'm', 'f') and c.reltuples >= 0 then c.reltuples::bigint end as estimated_rows,
			coalesce(parent.relname::text, '') as parent, coalesce(parent_namespace.nspname::text, '') as parent_schema,
			''::text as args, ''::text as returns
		from pg_class c join pg_namespace n on n.oid = c.relnamespace
		left join pg_inherits inheritance on inheritance.inhrelid = c.oid and c.relispartition
		left join pg_class parent on parent.oid = inheritance.inhparent
		left join pg_namespace parent_namespace on parent_namespace.oid = parent.relnamespace
		where n.nspname = $2 and c.relkind in ('r', 'p', 'v', 'm', 'f', 'S') and ` + schemaVisible("n", "c", "pg_class") + `
		union all
		select ` + routineKindCase + `, p.proname::text, pg_get_userbyid(p.proowner)::text, coalesce(obj_description(p.oid, 'pg_proc'), ''), null::bigint,
			'', '', pg_get_function_identity_arguments(p.oid), coalesce(pg_get_function_result(p.oid), '')
		from pg_proc p join pg_namespace n on n.oid = p.pronamespace
		where n.nspname = $2 and p.prokind in ('f', 'p', 'a', 'w') and ` + schemaVisible("n", "p", "pg_proc") + `
		union all
		select 'type', t.typname::text, pg_get_userbyid(t.typowner)::text, coalesce(obj_description(t.oid, 'pg_type'), ''), null::bigint, '', '', '', ''
		from pg_type t join pg_namespace n on n.oid = t.typnamespace
		where n.nspname = $2 and (t.typtype in ('e', 'd', 'r') or (t.typtype = 'c' and exists (select 1 from pg_class composite where composite.oid = t.typrelid and composite.relkind = 'c')))
			and ` + schemaVisible("n", "t", "pg_type") + `
	) objects order by ` + kindOrder + `, name, args limit $3`
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		var schemaComment string
		err := connection.QueryRow(ctx, `select coalesce(obj_description(oid, 'pg_namespace'), '') from pg_namespace where nspname = $1`, request.Schema).Scan(&schemaComment)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: schema %s", core.ErrObjectNotFound, request.Schema)
		}
		if err != nil {
			return err
		}
		node.Comment = schemaComment
		rows, err := connection.Query(ctx, listSQL, request.IncludeSystem, request.Schema, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var object core.SchemaObject
			var kind string
			if err := rows.Scan(&kind, &object.Name, &object.Owner, &object.Comment, &object.EstimatedRows, &object.Parent, &object.ParentSchema, &object.Arguments, &object.Returns); err != nil {
				return err
			}
			object.Kind = core.ObjectKind(kind)
			node.Objects = append(node.Objects, object)
		}
		return rows.Err()
	})
	if err != nil {
		return core.ObjectsResult{}, err
	}
	if len(node.Objects) > limit {
		node.Objects = node.Objects[:limit]
		truncated = true
	}
	return core.ObjectsResult{Schemas: []core.SchemaNode{node}, Truncated: truncated}, nil
}

// likeEscape escapes LIKE wildcards in text.
func likeEscape(text string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
}

// Search finds objects of this database by name.
func (source *Source) Search(ctx context.Context, request core.SearchRequest) (core.SearchResult, error) {
	limit := request.Limit
	if limit <= 0 {
		limit = core.DefaultSearchLimit
	}
	schemaPart, namePart := "", request.Query
	if dotIndex := strings.Index(request.Query, "."); dotIndex >= 0 {
		schemaPart, namePart = request.Query[:dotIndex], request.Query[dotIndex+1:]
	}
	schemaPattern := ""
	if schemaPart != "" {
		schemaPattern = "%" + likeEscape(schemaPart) + "%"
	}
	var kinds []string
	for _, kind := range request.Kinds {
		kinds = append(kinds, string(kind))
	}
	// $1 includeSystem, $2 name pattern body, $3 schema pattern, $4 kinds, $5 raw name, $6 limit.
	searchSQL := `select schema_name, kind, name, parent, args from (` + leanObjectsSQL() + `) objects
		where name ilike '%' || $2 || '%' and ($3 = '' or schema_name ilike $3) and ($4::text[] is null or kind = any($4))
		order by case when lower(name) = lower($5) then 0 when name ilike $2 || '%' then 1 else 2 end, length(name), schema_name, name, args
		limit $6`
	result := core.SearchResult{Results: []core.SearchHit{}}
	err := source.withExplorerConnection(ctx, explorerSearchTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		searchCtx, cancelSearch := context.WithTimeout(ctx, explorerSearchTimeout)
		defer cancelSearch()
		rows, err := connection.Query(searchCtx, searchSQL, request.IncludeSystem, likeEscape(namePart), schemaPattern, kinds, namePart, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			hit := core.SearchHit{Database: source.connectionConfig.Database}
			var kind string
			if err := rows.Scan(&hit.Schema, &kind, &hit.Name, &hit.Parent, &hit.Arguments); err != nil {
				return err
			}
			hit.Kind = core.ObjectKind(kind)
			result.Results = append(result.Results, hit)
		}
		return rows.Err()
	})
	if err != nil {
		return core.SearchResult{}, err
	}
	if len(result.Results) > limit {
		result.Results = result.Results[:limit]
		result.Truncated = true
	}
	return result, nil
}

// relationRefKinds are the kinds DescribeObject accepts.
func isRelationKind(kind core.ObjectKind) bool {
	switch kind {
	case core.ObjectTable, core.ObjectPartitionedTable, core.ObjectPartition, core.ObjectView,
		core.ObjectMaterializedView, core.ObjectForeignTable, core.ObjectSequence:
		return true
	}
	return false
}

// DescribeObject returns columns, indexes, constraints, triggers and foreign
// keys of one table, view, materialized view, foreign table or sequence.
func (source *Source) DescribeObject(ctx context.Context, ref core.ObjectRef) (core.ObjectDescription, error) {
	if !isRelationKind(ref.Kind) {
		return core.ObjectDescription{}, fmt.Errorf("%w: describe %s", core.ErrUnsupportedObjectKind, ref.Kind)
	}
	description := core.ObjectDescription{Kind: ref.Kind, Schema: ref.Schema, Name: ref.Name,
		Columns: []core.ColumnDescription{}, Indexes: []core.IndexDescription{}, Constraints: []core.ConstraintDescription{},
		Triggers: []core.TriggerDescription{}, ForeignKeys: []core.ForeignKeyDescription{}}
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		relationOID, comment, err := resolveRelation(ctx, connection, ref)
		if err != nil {
			return err
		}
		description.Comment = comment
		description.Columns, err = describeColumns(ctx, connection, relationOID)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		batch.Queue(`select index_class.relname::text, pg_get_indexdef(index_data.indexrelid), index_data.indisunique, index_data.indisprimary,
				exists (select 1 from pg_constraint backing where backing.conindid = index_data.indexrelid and backing.conrelid = index_data.indrelid and backing.contype in ('p', 'u', 'x'))
			from pg_index index_data join pg_class index_class on index_class.oid = index_data.indexrelid
			where index_data.indrelid = $1 order by index_class.relname`, relationOID)
		batch.Queue(`select conname::text, contype::text, pg_get_constraintdef(oid), convalidated from pg_constraint
			where conrelid = $1 and contype not in ('t', 'n') order by array_position(array['p','u','x','c','f'], contype::text), conname`, relationOID)
		batch.Queue(`select tgname::text, pg_get_triggerdef(oid), tgenabled <> 'D' from pg_trigger where tgrelid = $1 and not tgisinternal order by tgname`, relationOID)
		batch.Queue(`select constraint_data.conname::text,
				(select coalesce(array_agg(attribute.attname::text order by key_position.ordinal), '{}') from unnest(constraint_data.conkey) with ordinality key_position(attnum, ordinal)
					join pg_attribute attribute on attribute.attrelid = constraint_data.conrelid and attribute.attnum = key_position.attnum),
				referenced_namespace.nspname::text, referenced_class.relname::text,
				(select coalesce(array_agg(attribute.attname::text order by key_position.ordinal), '{}') from unnest(constraint_data.confkey) with ordinality key_position(attnum, ordinal)
					join pg_attribute attribute on attribute.attrelid = constraint_data.confrelid and attribute.attnum = key_position.attnum),
				constraint_data.confupdtype::text, constraint_data.confdeltype::text
			from pg_constraint constraint_data
			join pg_class referenced_class on referenced_class.oid = constraint_data.confrelid
			join pg_namespace referenced_namespace on referenced_namespace.oid = referenced_class.relnamespace
			where constraint_data.conrelid = $1 and constraint_data.contype = 'f' order by constraint_data.conname`, relationOID)
		results := connection.SendBatch(ctx, batch)
		defer results.Close()

		indexRows, err := results.Query()
		if err != nil {
			return err
		}
		for indexRows.Next() {
			var index core.IndexDescription
			if err := indexRows.Scan(&index.Name, &index.Definition, &index.Unique, &index.Primary, &index.BacksConstraint); err != nil {
				indexRows.Close()
				return err
			}
			description.Indexes = append(description.Indexes, index)
		}
		indexRows.Close()
		if err := indexRows.Err(); err != nil {
			return err
		}

		constraintRows, err := results.Query()
		if err != nil {
			return err
		}
		for constraintRows.Next() {
			var constraint core.ConstraintDescription
			var constraintType string
			if err := constraintRows.Scan(&constraint.Name, &constraintType, &constraint.Definition, &constraint.Validated); err != nil {
				constraintRows.Close()
				return err
			}
			constraint.Type = constraintTypeName(constraintType)
			description.Constraints = append(description.Constraints, constraint)
		}
		constraintRows.Close()
		if err := constraintRows.Err(); err != nil {
			return err
		}

		triggerRows, err := results.Query()
		if err != nil {
			return err
		}
		for triggerRows.Next() {
			var trigger core.TriggerDescription
			if err := triggerRows.Scan(&trigger.Name, &trigger.Definition, &trigger.Enabled); err != nil {
				triggerRows.Close()
				return err
			}
			description.Triggers = append(description.Triggers, trigger)
		}
		triggerRows.Close()
		if err := triggerRows.Err(); err != nil {
			return err
		}

		foreignKeyRows, err := results.Query()
		if err != nil {
			return err
		}
		defer foreignKeyRows.Close()
		for foreignKeyRows.Next() {
			var foreignKey core.ForeignKeyDescription
			var updateAction, deleteAction string
			if err := foreignKeyRows.Scan(&foreignKey.Name, &foreignKey.Columns, &foreignKey.ReferencedSchema, &foreignKey.ReferencedTable,
				&foreignKey.ReferencedColumns, &updateAction, &deleteAction); err != nil {
				return err
			}
			foreignKey.OnUpdate = foreignKeyAction(updateAction)
			foreignKey.OnDelete = foreignKeyAction(deleteAction)
			description.ForeignKeys = append(description.ForeignKeys, foreignKey)
		}
		return foreignKeyRows.Err()
	})
	return description, err
}

func constraintTypeName(code string) string {
	switch code {
	case "p":
		return "primary_key"
	case "f":
		return "foreign_key"
	case "u":
		return "unique"
	case "c":
		return "check"
	case "x":
		return "exclusion"
	}
	return code
}

func foreignKeyAction(code string) string {
	switch code {
	case "r":
		return "RESTRICT"
	case "c":
		return "CASCADE"
	case "n":
		return "SET NULL"
	case "d":
		return "SET DEFAULT"
	}
	return "NO ACTION"
}

func resolveRelation(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (relationOID uint32, comment string, err error) {
	err = connection.QueryRow(ctx, `select c.oid, coalesce(obj_description(c.oid, 'pg_class'), '') from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = $1 and c.relname = $2 and c.relkind in ('r', 'p', 'v', 'm', 'f', 'S')`, ref.Schema, ref.Name).Scan(&relationOID, &comment)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", fmt.Errorf("%w: %s.%s", core.ErrObjectNotFound, ref.Schema, ref.Name)
	}
	return relationOID, comment, err
}

func describeColumns(ctx context.Context, connection *pgx.Conn, relationOID uint32) ([]core.ColumnDescription, error) {
	rows, err := connection.Query(ctx, `select a.attname::text, format_type(a.atttypid, a.atttypmod), not a.attnotnull,
			coalesce(pg_get_expr(d.adbin, d.adrelid), ''), coalesce(col_description(a.attrelid, a.attnum), ''), a.attnum::int,
			coalesce(a.attnum = any (primary_key.conkey), false), a.attgenerated::text, a.attidentity::text
		from pg_attribute a
		left join pg_attrdef d on d.adrelid = a.attrelid and d.adnum = a.attnum
		left join pg_constraint primary_key on primary_key.conrelid = a.attrelid and primary_key.contype = 'p'
		where a.attrelid = $1 and a.attnum > 0 and not a.attisdropped order by a.attnum`, relationOID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := []core.ColumnDescription{}
	for rows.Next() {
		var column core.ColumnDescription
		var generated, identity string
		if err := rows.Scan(&column.Name, &column.Type, &column.Nullable, &column.Default, &column.Comment, &column.Ordinal, &column.IsPrimaryKey, &generated, &identity); err != nil {
			return nil, err
		}
		switch generated {
		case "s":
			column.Generated = "stored"
		case "v":
			column.Generated = "virtual"
		}
		switch identity {
		case "a":
			column.Identity = "always"
		case "d":
			column.Identity = "by_default"
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func quotedName(schema string, name string) string {
	return pgx.Identifier{schema, name}.Sanitize()
}

// ObjectDefinition returns DDL for one object.
func (source *Source) ObjectDefinition(ctx context.Context, ref core.ObjectRef) (core.ObjectDefinition, error) {
	var definition core.ObjectDefinition
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		var err error
		switch ref.Kind {
		case core.ObjectView, core.ObjectMaterializedView:
			definition, err = viewDefinition(ctx, connection, ref)
		case core.ObjectTable, core.ObjectPartitionedTable, core.ObjectPartition, core.ObjectForeignTable:
			definition, err = tableDefinition(ctx, connection, ref)
		case core.ObjectSequence:
			definition, err = sequenceDefinition(ctx, connection, ref)
		case core.ObjectFunction, core.ObjectProcedure, core.ObjectTriggerFunction:
			definition, err = routineDefinition(ctx, connection, ref)
		case core.ObjectAggregate:
			definition, err = aggregateDefinition(ctx, connection, ref)
		case core.ObjectType:
			definition, err = typeDefinition(ctx, connection, ref)
		default:
			err = fmt.Errorf("%w: definition of %s", core.ErrUnsupportedObjectKind, ref.Kind)
		}
		return err
	})
	return definition, err
}

func viewDefinition(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (core.ObjectDefinition, error) {
	var relationKind, body string
	err := connection.QueryRow(ctx, `select c.relkind::text, pg_get_viewdef(c.oid, true) from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = $1 and c.relname = $2 and c.relkind in ('v', 'm')`, ref.Schema, ref.Name).Scan(&relationKind, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ObjectDefinition{}, fmt.Errorf("%w: %s.%s", core.ErrObjectNotFound, ref.Schema, ref.Name)
	}
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	body = strings.TrimSpace(body)
	if relationKind == "m" {
		body = strings.TrimSuffix(body, ";")
		return core.ObjectDefinition{SQL: "CREATE MATERIALIZED VIEW " + quotedName(ref.Schema, ref.Name) + " AS\n" + body + "\nWITH DATA;"}, nil
	}
	return core.ObjectDefinition{SQL: "CREATE OR REPLACE VIEW " + quotedName(ref.Schema, ref.Name) + " AS\n" + body}, nil
}

func tableDefinition(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (core.ObjectDefinition, error) {
	relationOID, _, err := resolveRelation(ctx, connection, ref)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	var partitionBound, partitionKey, parentSchema, parentName string
	var relationKind string
	err = connection.QueryRow(ctx, `select c.relkind::text, coalesce(pg_get_expr(c.relpartbound, c.oid), ''),
			case when c.relkind = 'p' then pg_get_partkeydef(c.oid) else '' end,
			coalesce(parent_namespace.nspname::text, ''), coalesce(parent.relname::text, '')
		from pg_class c
		left join pg_inherits inheritance on inheritance.inhrelid = c.oid and c.relispartition
		left join pg_class parent on parent.oid = inheritance.inhparent
		left join pg_namespace parent_namespace on parent_namespace.oid = parent.relnamespace
		where c.oid = $1`, relationOID).Scan(&relationKind, &partitionBound, &partitionKey, &parentSchema, &parentName)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	var statements strings.Builder
	tableName := quotedName(ref.Schema, ref.Name)
	switch {
	case partitionBound != "":
		statements.WriteString("CREATE TABLE " + tableName + " PARTITION OF " + quotedName(parentSchema, parentName) + " " + partitionBound)
		if partitionKey != "" {
			statements.WriteString("\nPARTITION BY " + partitionKey)
		}
		statements.WriteString(";\n")
	default:
		columns, err := describeColumns(ctx, connection, relationOID)
		if err != nil {
			return core.ObjectDefinition{}, err
		}
		constraintRows, err := connection.Query(ctx, `select conname::text, pg_get_constraintdef(oid) from pg_constraint
			where conrelid = $1 and contype in ('p', 'u', 'x', 'c', 'f') order by array_position(array['p','u','x','c','f'], contype::text), conname`, relationOID)
		if err != nil {
			return core.ObjectDefinition{}, err
		}
		var definitionLines []string
		for _, column := range columns {
			definitionLines = append(definitionLines, "    "+columnDefinitionLine(column))
		}
		for constraintRows.Next() {
			var constraintName, constraintDefinition string
			if err := constraintRows.Scan(&constraintName, &constraintDefinition); err != nil {
				constraintRows.Close()
				return core.ObjectDefinition{}, err
			}
			definitionLines = append(definitionLines, "    CONSTRAINT "+pgx.Identifier{constraintName}.Sanitize()+" "+constraintDefinition)
		}
		constraintRows.Close()
		if err := constraintRows.Err(); err != nil {
			return core.ObjectDefinition{}, err
		}
		keyword := "CREATE TABLE "
		if ref.Kind == core.ObjectForeignTable {
			keyword = "CREATE FOREIGN TABLE "
		}
		statements.WriteString(keyword + tableName + " (\n" + strings.Join(definitionLines, ",\n") + "\n)")
		if partitionKey != "" {
			statements.WriteString("\nPARTITION BY " + partitionKey)
		}
		if ref.Kind == core.ObjectForeignTable {
			var serverName string
			var options []string
			err := connection.QueryRow(ctx, `select s.srvname::text, coalesce(ft.ftoptions, '{}') from pg_foreign_table ft join pg_foreign_server s on s.oid = ft.ftserver where ft.ftrelid = $1`,
				relationOID).Scan(&serverName, &options)
			if err != nil {
				return core.ObjectDefinition{}, err
			}
			statements.WriteString("\nSERVER " + pgx.Identifier{serverName}.Sanitize())
			if len(options) > 0 {
				var optionPairs []string
				for _, option := range options {
					optionName, optionValue, _ := strings.Cut(option, "=")
					optionPairs = append(optionPairs, pgx.Identifier{optionName}.Sanitize()+" '"+strings.ReplaceAll(optionValue, "'", "''")+"'")
				}
				statements.WriteString("\nOPTIONS (" + strings.Join(optionPairs, ", ") + ")")
			}
		}
		statements.WriteString(";\n")
	}
	indexRows, err := connection.Query(ctx, `select pg_get_indexdef(index_data.indexrelid) from pg_index index_data
		where index_data.indrelid = $1
			and not exists (select 1 from pg_constraint backing where backing.conindid = index_data.indexrelid and backing.conrelid = index_data.indrelid and backing.contype in ('p', 'u', 'x'))
			and not exists (select 1 from pg_inherits inheritance where inheritance.inhrelid = index_data.indexrelid)
		order by 1`, relationOID)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	defer indexRows.Close()
	for indexRows.Next() {
		var indexDefinition string
		if err := indexRows.Scan(&indexDefinition); err != nil {
			return core.ObjectDefinition{}, err
		}
		statements.WriteString(indexDefinition + ";\n")
	}
	if err := indexRows.Err(); err != nil {
		return core.ObjectDefinition{}, err
	}
	return core.ObjectDefinition{SQL: strings.TrimRight(statements.String(), "\n"), Approximate: true}, nil
}

func columnDefinitionLine(column core.ColumnDescription) string {
	line := pgx.Identifier{column.Name}.Sanitize() + " " + column.Type
	switch {
	case column.Generated != "":
		line += " GENERATED ALWAYS AS (" + column.Default + ") " + strings.ToUpper(column.Generated)
	case column.Identity == "always":
		line += " GENERATED ALWAYS AS IDENTITY"
	case column.Identity == "by_default":
		line += " GENERATED BY DEFAULT AS IDENTITY"
	case column.Default != "":
		line += " DEFAULT " + column.Default
	}
	if !column.Nullable {
		line += " NOT NULL"
	}
	return line
}

func sequenceDefinition(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (core.ObjectDefinition, error) {
	var dataType string
	var start, increment, minimum, maximum, cache int64
	var cycle bool
	err := connection.QueryRow(ctx, `select format_type(s.seqtypid, null), s.seqstart, s.seqincrement, s.seqmin, s.seqmax, s.seqcache, s.seqcycle
		from pg_sequence s join pg_class c on c.oid = s.seqrelid join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = $1 and c.relname = $2`, ref.Schema, ref.Name).Scan(&dataType, &start, &increment, &minimum, &maximum, &cache, &cycle)
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ObjectDefinition{}, fmt.Errorf("%w: %s.%s", core.ErrObjectNotFound, ref.Schema, ref.Name)
	}
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	cycleClause := "NO CYCLE"
	if cycle {
		cycleClause = "CYCLE"
	}
	sql := fmt.Sprintf("CREATE SEQUENCE %s\n    AS %s\n    START WITH %d\n    INCREMENT BY %d\n    MINVALUE %d\n    MAXVALUE %d\n    CACHE %d\n    %s;",
		quotedName(ref.Schema, ref.Name), dataType, start, increment, minimum, maximum, cache, cycleClause)
	return core.ObjectDefinition{SQL: sql, Approximate: true}, nil
}

// resolveRoutine finds a routine by schema, name and identity arguments.
func resolveRoutine(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef, allowedKinds string) (routineOID uint32, err error) {
	err = connection.QueryRow(ctx, `select p.oid from pg_proc p join pg_namespace n on n.oid = p.pronamespace
		where n.nspname = $1 and p.proname = $2 and pg_get_function_identity_arguments(p.oid) = $3 and strpos($4, p.prokind::text) > 0`,
		ref.Schema, ref.Name, ref.Arguments, allowedKinds).Scan(&routineOID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("%w: %s.%s(%s)", core.ErrObjectNotFound, ref.Schema, ref.Name, ref.Arguments)
	}
	return routineOID, err
}

func routineDefinition(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (core.ObjectDefinition, error) {
	allowedKinds := "fw"
	if ref.Kind == core.ObjectProcedure {
		allowedKinds = "p"
	}
	routineOID, err := resolveRoutine(ctx, connection, ref, allowedKinds)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	var functionDefinition string
	if err := connection.QueryRow(ctx, `select pg_get_functiondef($1::oid)`, routineOID).Scan(&functionDefinition); err != nil {
		return core.ObjectDefinition{}, err
	}
	return core.ObjectDefinition{SQL: strings.TrimSpace(functionDefinition) + ";"}, nil
}

func aggregateDefinition(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (core.ObjectDefinition, error) {
	routineOID, err := resolveRoutine(ctx, connection, ref, "a")
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	var transitionFunction, stateType, finalFunction, combineFunction, initialCondition, sortOperator string
	err = connection.QueryRow(ctx, `select a.aggtransfn::text, format_type(a.aggtranstype, null),
			case when a.aggfinalfn::oid <> 0 then a.aggfinalfn::text else '' end,
			case when a.aggcombinefn::oid <> 0 then a.aggcombinefn::text else '' end,
			coalesce(a.agginitval, ''), case when a.aggsortop <> 0 then a.aggsortop::regoperator::text else '' end
		from pg_aggregate a where a.aggfnoid::oid = $1::oid`, routineOID).Scan(&transitionFunction, &stateType, &finalFunction, &combineFunction, &initialCondition, &sortOperator)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	options := []string{"    SFUNC = " + transitionFunction, "    STYPE = " + stateType}
	if finalFunction != "" {
		options = append(options, "    FINALFUNC = "+finalFunction)
	}
	if combineFunction != "" {
		options = append(options, "    COMBINEFUNC = "+combineFunction)
	}
	if initialCondition != "" {
		options = append(options, "    INITCOND = '"+strings.ReplaceAll(initialCondition, "'", "''")+"'")
	}
	if sortOperator != "" {
		options = append(options, "    SORTOP = "+sortOperator)
	}
	sql := "CREATE AGGREGATE " + quotedName(ref.Schema, ref.Name) + "(" + ref.Arguments + ") (\n" + strings.Join(options, ",\n") + "\n);"
	return core.ObjectDefinition{SQL: sql, Approximate: true}, nil
}

func typeDefinition(ctx context.Context, connection *pgx.Conn, ref core.ObjectRef) (core.ObjectDefinition, error) {
	var typeOID uint32
	var typeKind string
	err := connection.QueryRow(ctx, `select t.oid, t.typtype::text from pg_type t join pg_namespace n on n.oid = t.typnamespace
		where n.nspname = $1 and t.typname = $2 and t.typtype in ('e', 'd', 'c', 'r')`, ref.Schema, ref.Name).Scan(&typeOID, &typeKind)
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ObjectDefinition{}, fmt.Errorf("%w: %s.%s", core.ErrObjectNotFound, ref.Schema, ref.Name)
	}
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	typeName := quotedName(ref.Schema, ref.Name)
	switch typeKind {
	case "e":
		labels, err := queryStrings(ctx, connection, `select quote_literal(enumlabel) from pg_enum where enumtypid = $1 order by enumsortorder`, typeOID)
		if err != nil {
			return core.ObjectDefinition{}, err
		}
		return core.ObjectDefinition{SQL: "CREATE TYPE " + typeName + " AS ENUM (" + strings.Join(labels, ", ") + ");", Approximate: true}, nil
	case "c":
		attributes, err := queryStrings(ctx, connection, `select quote_ident(a.attname) || ' ' || format_type(a.atttypid, a.atttypmod)
			from pg_attribute a join pg_type t on t.typrelid = a.attrelid where t.oid = $1 and a.attnum > 0 and not a.attisdropped order by a.attnum`, typeOID)
		if err != nil {
			return core.ObjectDefinition{}, err
		}
		return core.ObjectDefinition{SQL: "CREATE TYPE " + typeName + " AS (\n    " + strings.Join(attributes, ",\n    ") + "\n);", Approximate: true}, nil
	case "r":
		subtypes, err := queryStrings(ctx, connection, `select format_type(rngsubtype, null) from pg_range where rngtypid = $1`, typeOID)
		if err != nil || len(subtypes) == 0 {
			return core.ObjectDefinition{}, err
		}
		return core.ObjectDefinition{SQL: "CREATE TYPE " + typeName + " AS RANGE (SUBTYPE = " + subtypes[0] + ");", Approximate: true}, nil
	}
	var baseType, defaultExpression string
	var notNull bool
	if err := connection.QueryRow(ctx, `select format_type(typbasetype, typtypmod), coalesce(typdefault, ''), typnotnull from pg_type where oid = $1`, typeOID).Scan(&baseType, &defaultExpression, &notNull); err != nil {
		return core.ObjectDefinition{}, err
	}
	sql := "CREATE DOMAIN " + typeName + " AS " + baseType
	if defaultExpression != "" {
		sql += "\n    DEFAULT " + defaultExpression
	}
	if notNull {
		sql += "\n    NOT NULL"
	}
	checks, err := queryStrings(ctx, connection, `select 'CONSTRAINT ' || quote_ident(conname) || ' ' || pg_get_constraintdef(oid) from pg_constraint where contypid = $1 and contype = 'c' order by conname`, typeOID)
	if err != nil {
		return core.ObjectDefinition{}, err
	}
	for _, check := range checks {
		sql += "\n    " + check
	}
	return core.ObjectDefinition{SQL: sql + ";", Approximate: true}, nil
}

func queryStrings(ctx context.Context, connection *pgx.Conn, statement string, arguments ...any) ([]string, error) {
	rows, err := connection.Query(ctx, statement, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// ServerVersionNumber returns SHOW server_version_num on a short-lived explorer connection.
func (source *Source) ServerVersionNumber(ctx context.Context) (int, error) {
	var versionNumber int
	err := source.withExplorerConnection(ctx, 5*time.Second, func(ctx context.Context, connection *pgx.Conn) error {
		var versionText string
		if err := connection.QueryRow(ctx, "SHOW server_version_num").Scan(&versionText); err != nil {
			return err
		}
		parsed, err := strconv.Atoi(versionText)
		versionNumber = parsed
		return err
	})
	return versionNumber, err
}
