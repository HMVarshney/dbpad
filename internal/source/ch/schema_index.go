package ch

import (
	"context"

	"dbpad/internal/core"
)

var _ core.NameIndexSource = (*Source)(nil)

// IndexDatabase lists one database's objects for the name index. The equality
// filter on database lets ClickHouse enumerate only that database (a
// server-wide system.tables query is very slow with ~200,000 tables), and only
// cheap columns are read.
func (source *Source) IndexDatabase(ctx context.Context, database string) ([]core.IndexEntry, error) {
	rows, err := source.connection.Query(source.explorerContext(ctx, map[string]string{"database": database}, 60),
		`select name, engine from system.tables where database = {database:String} and not is_temporary and not startsWith(name, '.inner')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []core.IndexEntry
	for rows.Next() {
		entry := core.IndexEntry{Database: database}
		if err := rows.Scan(&entry.Name, &entry.Engine); err != nil {
			return nil, err
		}
		entry.Kind = objectKindOfEngine(entry.Engine)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// IndexGlobal lists user-defined functions and dictionaries defined in server
// configuration (DDL dictionaries are tables of their database).
func (source *Source) IndexGlobal(ctx context.Context) ([]core.IndexEntry, error) {
	var entries []core.IndexEntry
	functionNames, err := source.userDefinedFunctionNames(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, functionName := range functionNames {
		entries = append(entries, core.IndexEntry{Kind: core.ObjectFunction, Name: functionName})
	}
	rows, err := source.connection.Query(source.explorerContext(ctx, nil, explorerStatementSeconds),
		`select name from system.dictionaries where database = ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		entry := core.IndexEntry{Kind: core.ObjectDictionary}
		if err := rows.Scan(&entry.Name); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
