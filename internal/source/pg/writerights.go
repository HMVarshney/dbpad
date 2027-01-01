package pg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"dbpad/internal/core"
)

var _ core.WriteRightsSource = (*Source)(nil)

const (
	maxCheckedDatabases  = 50
	checkedAtOnce        = 4
	maxNamedDatabases    = 3
	serverWriteRightsSQL = `
	select
		exists (select 1 from pg_roles where rolsuper and pg_has_role(current_user, oid, 'MEMBER')),
		exists (select 1 from pg_roles where rolname = current_user and (rolcreaterole or rolcreatedb)),
		(select coalesce(array_agg(datname::text order by datname <> current_database(), datname), '{}') from pg_database
			where datallowconn and not datistemplate and has_database_privilege(oid, 'CONNECT'))`
	databaseWriteRightsSQL = `
	with user_schemas as (
		select oid, nspname from pg_namespace where nspname <> 'information_schema' and nspname !~ '^pg_'
	), writable_tables as (
		select format('%I.%I', user_schemas.nspname, pg_class.relname) as table_name
		from pg_class join user_schemas on user_schemas.oid = pg_class.relnamespace
		where pg_class.relkind in ('r', 'p', 'v', 'm', 'f')
			and (has_table_privilege(pg_class.oid, 'INSERT, UPDATE, DELETE, TRUNCATE') or has_any_column_privilege(pg_class.oid, 'INSERT, UPDATE'))
	)
	select
		has_database_privilege(current_database(), 'CREATE'),
		(select count(*) from writable_tables),
		(select coalesce(array_agg(table_name), '{}') from (select table_name from writable_tables order by table_name limit 3) as examples),
		(select coalesce(array_agg(quote_ident(nspname) order by nspname), '{}') from user_schemas where has_schema_privilege(oid, 'CREATE'))`
)

// WriteRights names what the user may change in every database it can open, since AI tools may query any of them. It
// reads the server's own list of rights and writes nothing. An error beside rights = some databases were not checked.
func (source *Source) WriteRights(ctx context.Context) ([]string, error) {
	connection, err := pgx.ConnectConfig(ctx, source.connectionConfig.Copy())
	if err != nil {
		return nil, err
	}
	defer connection.Close(context.WithoutCancel(ctx))
	var isSuperuser, managesRolesOrDatabases bool
	var databases []string
	if err := connection.QueryRow(ctx, serverWriteRightsSQL).Scan(&isSuperuser, &managesRolesOrDatabases, &databases); err != nil {
		return nil, err
	}
	if isSuperuser {
		return []string{"everything: it is a superuser, or can become one"}, nil
	}
	var problems []error
	if len(databases) > maxCheckedDatabases {
		problems = append(problems, fmt.Errorf("only %d of %d databases were checked", maxCheckedDatabases, len(databases)))
		databases = databases[:maxCheckedDatabases]
	}
	rightsPerDatabase := make([][]string, len(databases))
	errorPerDatabase := make([]error, len(databases))
	checkSlots := make(chan struct{}, checkedAtOnce)
	var checks sync.WaitGroup
	for i, database := range databases {
		checks.Go(func() {
			checkSlots <- struct{}{}
			defer func() { <-checkSlots }()
			rightsPerDatabase[i], errorPerDatabase[i] = source.databaseWriteRights(ctx, database)
		})
	}
	checks.Wait()
	var rights []string
	databasesOfRight := map[string][]string{}
	for i, database := range databases {
		if errorPerDatabase[i] != nil {
			problems = append(problems, fmt.Errorf("database %s: %w", database, errorPerDatabase[i]))
		}
		for _, right := range rightsPerDatabase[i] {
			if databasesOfRight[right] == nil {
				rights = append(rights, right)
			}
			databasesOfRight[right] = append(databasesOfRight[right], database)
		}
	}
	for i, right := range rights {
		rights[i] = right + " (" + nameDatabases(databasesOfRight[right]) + ")"
	}
	if managesRolesOrDatabases {
		rights = append(rights, "create users or databases")
	}
	if len(problems) > 1 {
		problems = []error{fmt.Errorf("%w (and %d more problems)", problems[0], len(problems)-1)}
	}
	return rights, errors.Join(problems...)
}

func nameDatabases(databases []string) string {
	if len(databases) == 1 {
		return "database " + databases[0]
	}
	if others := len(databases) - maxNamedDatabases; others > 0 {
		return fmt.Sprintf("databases %s and %d more", strings.Join(databases[:maxNamedDatabases], ", "), others)
	}
	return "databases " + strings.Join(databases, ", ")
}

func (source *Source) databaseWriteRights(ctx context.Context, database string) ([]string, error) {
	databaseConfig := source.connectionConfig.Copy()
	databaseConfig.Database = database
	connection, err := pgx.ConnectConfig(ctx, databaseConfig)
	if err != nil {
		var serverError *pgconn.PgError
		if errors.As(err, &serverError) && (strings.HasPrefix(serverError.Code, "28") || serverError.Code == "42501") {
			return nil, nil // the server refuses this login here, so AI tools cannot get in either
		}
		return nil, err
	}
	defer connection.Close(context.WithoutCancel(ctx))
	var createsSchemas bool
	var writableCount int64
	var exampleTables, creatableSchemas []string
	if err := connection.QueryRow(ctx, databaseWriteRightsSQL).Scan(&createsSchemas, &writableCount, &exampleTables, &creatableSchemas); err != nil {
		return nil, err
	}
	var rights []string
	if writableCount > 0 {
		right := "the data of " + strings.Join(exampleTables, ", ")
		if others := writableCount - int64(len(exampleTables)); others > 0 {
			right += fmt.Sprintf(" and %d more", others)
		}
		rights = append(rights, right)
	}
	if len(creatableSchemas) > 0 {
		rights = append(rights, "create tables in "+strings.Join(creatableSchemas, ", "))
	}
	if createsSchemas {
		rights = append(rights, "create schemas")
	}
	return rights, nil
}
