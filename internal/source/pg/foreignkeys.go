package pg

import (
	"context"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
)

var _ core.ForeignKeySource = (*Source)(nil)

// keyColumnsSQL lists a constraint's key columns (conkey or confkey) of the
// given table, in key order, as parallel name and attnum arrays.
func keyColumnsSQL(keyColumn string, tableColumn string) string {
	return `(select coalesce(array_agg(attribute.attname::text order by key_position.ordinal), '{}') from unnest(constraint_data.` + keyColumn + `) with ordinality key_position(attnum, ordinal)
			join pg_attribute attribute on attribute.attrelid = constraint_data.` + tableColumn + ` and attribute.attnum = key_position.attnum),
		(select coalesce(array_agg(key_position.attnum::int order by key_position.ordinal), '{}') from unnest(constraint_data.` + keyColumn + `) with ordinality key_position(attnum, ordinal))`
}

func keyColumns(names []string, numbers []int32) []core.ForeignKeyColumn {
	columns := make([]core.ForeignKeyColumn, 0, len(names))
	for index, name := range names {
		number := 0
		if index < len(numbers) {
			number = int(numbers[index])
		}
		columns = append(columns, core.ForeignKeyColumn{Name: name, Number: number})
	}
	return columns
}

// ForeignKeys returns the foreign keys that leave and enter one table, read
// from pg_constraint. Names come from the catalog; the OID is a bound
// parameter. A table that does not exist has none.
func (source *Source) ForeignKeys(ctx context.Context, tableOID uint32) (core.ForeignKeys, error) {
	foreignKeys := core.ForeignKeys{Outgoing: []core.OutgoingForeignKey{}, Incoming: []core.IncomingForeignKey{}}
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		outgoingRows, err := connection.Query(ctx, `select constraint_data.conname::text,
				`+keyColumnsSQL("conkey", "conrelid")+`,
				target_namespace.nspname::text, target_class.relname::text, constraint_data.confrelid::oid,
				(select coalesce(array_agg(attribute.attname::text order by key_position.ordinal), '{}') from unnest(constraint_data.confkey) with ordinality key_position(attnum, ordinal)
					join pg_attribute attribute on attribute.attrelid = constraint_data.confrelid and attribute.attnum = key_position.attnum)
			from pg_constraint constraint_data
			join pg_class target_class on target_class.oid = constraint_data.confrelid
			join pg_namespace target_namespace on target_namespace.oid = target_class.relnamespace
			where constraint_data.contype = 'f' and constraint_data.conrelid = $1::oid
			order by constraint_data.conname`, tableOID)
		if err != nil {
			return err
		}
		for outgoingRows.Next() {
			var outgoing core.OutgoingForeignKey
			var ownNames, targetNames []string
			var ownNumbers []int32
			if err := outgoingRows.Scan(&outgoing.ConstraintName, &ownNames, &ownNumbers,
				&outgoing.Target.Schema, &outgoing.Target.Table, &outgoing.Target.OID, &targetNames); err != nil {
				outgoingRows.Close()
				return err
			}
			outgoing.Columns = keyColumns(ownNames, ownNumbers)
			outgoing.Target.Columns = targetNames
			foreignKeys.Outgoing = append(foreignKeys.Outgoing, outgoing)
		}
		outgoingRows.Close()
		if err := outgoingRows.Err(); err != nil {
			return err
		}

		incomingRows, err := connection.Query(ctx, `select constraint_data.conname::text,
				source_namespace.nspname::text, source_class.relname::text, constraint_data.conrelid::oid,
				(select coalesce(array_agg(attribute.attname::text order by key_position.ordinal), '{}') from unnest(constraint_data.conkey) with ordinality key_position(attnum, ordinal)
					join pg_attribute attribute on attribute.attrelid = constraint_data.conrelid and attribute.attnum = key_position.attnum),
				`+keyColumnsSQL("confkey", "confrelid")+`
			from pg_constraint constraint_data
			join pg_class source_class on source_class.oid = constraint_data.conrelid
			join pg_namespace source_namespace on source_namespace.oid = source_class.relnamespace
			where constraint_data.contype = 'f' and constraint_data.confrelid = $1::oid
			order by source_namespace.nspname, source_class.relname, constraint_data.conname`, tableOID)
		if err != nil {
			return err
		}
		defer incomingRows.Close()
		for incomingRows.Next() {
			var incoming core.IncomingForeignKey
			var sourceNames, ownNames []string
			var ownNumbers []int32
			if err := incomingRows.Scan(&incoming.ConstraintName, &incoming.Source.Schema, &incoming.Source.Table,
				&incoming.Source.OID, &sourceNames, &ownNames, &ownNumbers); err != nil {
				return err
			}
			incoming.Source.Columns = sourceNames
			incoming.Columns = keyColumns(ownNames, ownNumbers)
			foreignKeys.Incoming = append(foreignKeys.Incoming, incoming)
		}
		return incomingRows.Err()
	})
	return foreignKeys, err
}
