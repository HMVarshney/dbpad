package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
)

var _ core.EditableSession = (*Session)(nil)

const editSavepoint = "dbpad_edit"

// tableCatalog is what the catalog says about a table, looked up by OID in the
// session. Everything the edit statements interpolate (identifiers, type
// names) comes from here, never from the client.
type tableCatalog struct {
	schema           string
	table            string
	relationKind     string
	keyColumns       []string
	columnTypes      map[string]string // column name → format_type()
	columnNameByAttr map[int16]string
}

func (session *Session) loadTableCatalog(ctx context.Context, tableOID uint32) (tableCatalog, error) {
	catalog := tableCatalog{columnTypes: map[string]string{}, columnNameByAttr: map[int16]string{}}
	err := session.connection.QueryRow(ctx,
		`select n.nspname, c.relname, c.relkind::text from pg_class c join pg_namespace n on n.oid = c.relnamespace where c.oid = $1`,
		tableOID).Scan(&catalog.schema, &catalog.table, &catalog.relationKind)
	if errors.Is(err, pgx.ErrNoRows) {
		return catalog, fmt.Errorf("%w: the table no longer exists", core.ErrEditInvalid)
	}
	if err != nil {
		return catalog, err
	}

	attributeRows, err := session.connection.Query(ctx,
		`select attnum, attname, format_type(atttypid, atttypmod) from pg_attribute where attrelid = $1 and attnum > 0 and not attisdropped`, tableOID)
	if err != nil {
		return catalog, err
	}
	for attributeRows.Next() {
		var attributeNumber int16
		var columnName, columnType string
		if err := attributeRows.Scan(&attributeNumber, &columnName, &columnType); err != nil {
			attributeRows.Close()
			return catalog, err
		}
		catalog.columnTypes[columnName] = columnType
		catalog.columnNameByAttr[attributeNumber] = columnName
	}
	attributeRows.Close()
	if err := attributeRows.Err(); err != nil {
		return catalog, err
	}

	keyRows, err := session.connection.Query(ctx,
		`select a.attname from pg_index i join pg_attribute a on a.attrelid = i.indrelid and a.attnum = any(i.indkey)
		 where i.indrelid = $1 and i.indisprimary order by array_position(i.indkey::int2[], a.attnum)`, tableOID)
	if err != nil {
		return catalog, err
	}
	for keyRows.Next() {
		var keyColumn string
		if err := keyRows.Scan(&keyColumn); err != nil {
			keyRows.Close()
			return catalog, err
		}
		catalog.keyColumns = append(catalog.keyColumns, keyColumn)
	}
	keyRows.Close()
	return catalog, keyRows.Err()
}

// DescribeEditable decides from the result columns' provenance whether the
// result is editable.
func (session *Session) DescribeEditable(ctx context.Context, columns []core.Column) (core.EditTarget, error) {
	if session.connection.IsClosed() {
		return core.EditTarget{}, core.ErrSessionLost
	}
	if session.readOnly {
		return core.EditTarget{Reason: "read-only profile"}, nil
	}
	if session.connection.PgConn().TxStatus() == 'E' {
		return core.EditTarget{Reason: "the transaction is in a failed state; roll it back first"}, nil
	}
	tableOIDs := map[uint32]bool{}
	var tableOID uint32
	for _, column := range columns {
		if column.SourceTableOID != 0 {
			tableOIDs[column.SourceTableOID] = true
			tableOID = column.SourceTableOID
		}
	}
	if len(tableOIDs) == 0 {
		return core.EditTarget{Reason: "the result has no table columns"}, nil
	}
	if len(tableOIDs) > 1 {
		return core.EditTarget{Reason: "columns from several tables"}, nil
	}

	catalog, err := session.loadTableCatalog(ctx, tableOID)
	if errors.Is(err, core.ErrEditInvalid) {
		return core.EditTarget{Reason: "the table no longer exists"}, nil
	}
	if err != nil {
		return core.EditTarget{}, err
	}
	target := core.EditTarget{Schema: catalog.schema, Table: catalog.table, TableOID: tableOID, KeyColumns: catalog.keyColumns}
	if catalog.relationKind != "r" && catalog.relationKind != "p" {
		target.Reason = "not a plain table (" + describeRelationKind(catalog.relationKind) + ")"
		return target, nil
	}
	if len(catalog.keyColumns) == 0 {
		target.Reason = "no primary key"
		return target, nil
	}
	target.ColumnNames = map[int]string{}
	presentColumns := map[string]bool{}
	for columnIndex, column := range columns {
		if column.SourceTableOID == 0 {
			continue
		}
		columnName, known := catalog.columnNameByAttr[column.SourceColumnNumber]
		if !known {
			continue
		}
		target.ColumnNames[columnIndex] = columnName
		presentColumns[columnName] = true
	}
	for _, keyColumn := range catalog.keyColumns {
		if !presentColumns[keyColumn] {
			target.Reason = "primary key column " + keyColumn + " is not in the result"
			target.ColumnNames = nil
			return target, nil
		}
	}
	target.Editable = true
	return target, nil
}

func describeRelationKind(relationKind string) string {
	switch relationKind {
	case "v":
		return "view"
	case "m":
		return "materialized view"
	case "f":
		return "foreign table"
	case "S":
		return "sequence"
	case "i", "I":
		return "index"
	}
	return "relkind " + relationKind
}

// preparedChange is one change turned into SQL: Statement uses $n with
// bound Arguments; Display has the values as literals and is never executed.
type preparedChange struct {
	Statement string
	Arguments []any
	Display   string
	Describe  string
}

// prepareChanges validates the changes against the catalog and builds the
// statements. The target is only trusted for the table OID and column names,
// and the column names are re-checked against the catalog.
func (session *Session) prepareChanges(ctx context.Context, target core.EditTarget, changes []core.RowChange) ([]preparedChange, error) {
	if session.readOnly {
		return nil, core.ErrReadOnlyProfile
	}
	if !target.Editable || target.TableOID == 0 {
		return nil, fmt.Errorf("%w: result is not editable: %s", core.ErrEditInvalid, target.Reason)
	}
	if len(changes) == 0 {
		return nil, fmt.Errorf("%w: no changes", core.ErrEditInvalid)
	}
	catalog, err := session.loadTableCatalog(ctx, target.TableOID)
	if err != nil {
		return nil, err
	}
	if catalog.relationKind != "r" && catalog.relationKind != "p" {
		return nil, fmt.Errorf("%w: not a plain table", core.ErrEditInvalid)
	}
	if len(catalog.keyColumns) == 0 {
		return nil, fmt.Errorf("%w: the table has no primary key", core.ErrEditInvalid)
	}
	allowedColumns := map[string]bool{}
	for _, columnName := range target.ColumnNames {
		if _, existsInTable := catalog.columnTypes[columnName]; !existsInTable {
			return nil, fmt.Errorf("%w: unknown column %q", core.ErrEditInvalid, columnName)
		}
		allowedColumns[columnName] = true
	}
	qualifiedTable := pgx.Identifier{catalog.schema, catalog.table}.Sanitize()

	prepared := make([]preparedChange, 0, len(changes))
	for changeIndex, rowChange := range changes {
		builder := newStatementBuilder(catalog, allowedColumns)
		var statement preparedChange
		var buildErr error
		switch rowChange.Kind {
		case "update":
			statement, buildErr = builder.update(qualifiedTable, rowChange)
		case "insert":
			statement, buildErr = builder.insert(qualifiedTable, rowChange)
		case "delete":
			statement, buildErr = builder.delete(qualifiedTable, rowChange)
		default:
			buildErr = fmt.Errorf("unknown change kind %q", rowChange.Kind)
		}
		if buildErr != nil {
			return nil, fmt.Errorf("%w: change %d (%s): %v", core.ErrEditInvalid, changeIndex+1, rowChange.Kind, buildErr)
		}
		statement.Describe = fmt.Sprintf("change %d (%s)", changeIndex+1, rowChange.Kind)
		prepared = append(prepared, statement)
	}
	return prepared, nil
}

type statementBuilder struct {
	catalog        tableCatalog
	allowedColumns map[string]bool
	arguments      []any
}

func newStatementBuilder(catalog tableCatalog, allowedColumns map[string]bool) *statementBuilder {
	return &statementBuilder{catalog: catalog, allowedColumns: allowedColumns}
}

// placeholder binds a value and returns its SQL and display forms. The value
// is always a text parameter cast to the column type, so every type works.
func (builder *statementBuilder) placeholder(columnName string, value any) (sqlText string, displayText string, err error) {
	boundValue, err := bindableValue(value)
	if err != nil {
		return "", "", fmt.Errorf("column %q: %v", columnName, err)
	}
	if boundValue == nil {
		return "NULL", "NULL", nil
	}
	builder.arguments = append(builder.arguments, boundValue)
	return fmt.Sprintf("($%d::text)::%s", len(builder.arguments), builder.catalog.columnTypes[columnName]),
		displayLiteral(value, boundValue.(string)), nil
}

func sortedKeys(values map[string]any) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (builder *statementBuilder) checkColumns(values map[string]any) error {
	for columnName := range values {
		if !builder.allowedColumns[columnName] {
			return fmt.Errorf("column %q is not part of this result's table", columnName)
		}
	}
	return nil
}

func (builder *statementBuilder) whereClause(rowChange core.RowChange) (sqlText string, displayText string, err error) {
	if len(rowChange.Key) != len(builder.catalog.keyColumns) {
		return "", "", fmt.Errorf("key must contain exactly the primary key columns %v", builder.catalog.keyColumns)
	}
	var sqlConditions, displayConditions []string
	for _, keyColumn := range builder.catalog.keyColumns {
		keyValue, present := rowChange.Key[keyColumn]
		if !present {
			return "", "", fmt.Errorf("key is missing primary key column %q", keyColumn)
		}
		if keyValue == nil {
			return "", "", fmt.Errorf("key column %q cannot be null", keyColumn)
		}
		placeholderSQL, placeholderDisplay, err := builder.placeholder(keyColumn, keyValue)
		if err != nil {
			return "", "", err
		}
		quotedColumn := pgx.Identifier{keyColumn}.Sanitize()
		sqlConditions = append(sqlConditions, quotedColumn+" = "+placeholderSQL)
		displayConditions = append(displayConditions, quotedColumn+" = "+placeholderDisplay)
	}
	return strings.Join(sqlConditions, " AND "), strings.Join(displayConditions, " AND "), nil
}

func (builder *statementBuilder) update(qualifiedTable string, rowChange core.RowChange) (preparedChange, error) {
	if len(rowChange.Values) == 0 {
		return preparedChange{}, errors.New("update needs at least one value")
	}
	if err := builder.checkColumns(rowChange.Values); err != nil {
		return preparedChange{}, err
	}
	var sqlAssignments, displayAssignments []string
	for _, columnName := range sortedKeys(rowChange.Values) {
		placeholderSQL, placeholderDisplay, err := builder.placeholder(columnName, rowChange.Values[columnName])
		if err != nil {
			return preparedChange{}, err
		}
		quotedColumn := pgx.Identifier{columnName}.Sanitize()
		sqlAssignments = append(sqlAssignments, quotedColumn+" = "+placeholderSQL)
		displayAssignments = append(displayAssignments, quotedColumn+" = "+placeholderDisplay)
	}
	whereSQL, whereDisplay, err := builder.whereClause(rowChange)
	if err != nil {
		return preparedChange{}, err
	}
	return preparedChange{
		Statement: "UPDATE " + qualifiedTable + " SET " + strings.Join(sqlAssignments, ", ") + " WHERE " + whereSQL,
		Arguments: builder.arguments,
		Display:   "UPDATE " + qualifiedTable + " SET " + strings.Join(displayAssignments, ", ") + " WHERE " + whereDisplay,
	}, nil
}

func (builder *statementBuilder) delete(qualifiedTable string, rowChange core.RowChange) (preparedChange, error) {
	whereSQL, whereDisplay, err := builder.whereClause(rowChange)
	if err != nil {
		return preparedChange{}, err
	}
	return preparedChange{
		Statement: "DELETE FROM " + qualifiedTable + " WHERE " + whereSQL,
		Arguments: builder.arguments,
		Display:   "DELETE FROM " + qualifiedTable + " WHERE " + whereDisplay,
	}, nil
}

func (builder *statementBuilder) insert(qualifiedTable string, rowChange core.RowChange) (preparedChange, error) {
	if len(rowChange.Key) > 0 {
		return preparedChange{}, errors.New("insert takes values, not a key")
	}
	if len(rowChange.Values) == 0 {
		return preparedChange{
			Statement: "INSERT INTO " + qualifiedTable + " DEFAULT VALUES",
			Display:   "INSERT INTO " + qualifiedTable + " DEFAULT VALUES",
		}, nil
	}
	if err := builder.checkColumns(rowChange.Values); err != nil {
		return preparedChange{}, err
	}
	var quotedColumns, sqlValues, displayValues []string
	for _, columnName := range sortedKeys(rowChange.Values) {
		placeholderSQL, placeholderDisplay, err := builder.placeholder(columnName, rowChange.Values[columnName])
		if err != nil {
			return preparedChange{}, err
		}
		quotedColumns = append(quotedColumns, pgx.Identifier{columnName}.Sanitize())
		sqlValues = append(sqlValues, placeholderSQL)
		displayValues = append(displayValues, placeholderDisplay)
	}
	columnList := " (" + strings.Join(quotedColumns, ", ") + ") VALUES ("
	return preparedChange{
		Statement: "INSERT INTO " + qualifiedTable + columnList + strings.Join(sqlValues, ", ") + ")",
		Arguments: builder.arguments,
		Display:   "INSERT INTO " + qualifiedTable + columnList + strings.Join(displayValues, ", ") + ")",
	}, nil
}

// bindableValue converts a JSON value to the text parameter Postgres casts to
// the column type: strings as-is, numbers and booleans as text, objects and
// arrays as JSON text, null as nil.
func bindableValue(value any) (any, error) {
	switch typedValue := value.(type) {
	case nil:
		return nil, nil
	case string:
		return typedValue, nil
	case json.Number:
		return typedValue.String(), nil
	case float64:
		return strconv.FormatFloat(typedValue, 'f', -1, 64), nil
	case bool, int, int32, int64, uint, uint32, uint64, float32:
		return fmt.Sprint(typedValue), nil
	case map[string]any, []any:
		encoded, err := json.Marshal(typedValue)
		if err != nil {
			return nil, err
		}
		return string(encoded), nil
	}
	return nil, fmt.Errorf("unsupported value type %T", value)
}

// displayLiteral renders a value for the preview. Never executed.
func displayLiteral(original any, boundText string) string {
	switch original.(type) {
	case bool, json.Number, float64, int, int32, int64:
		if boundText != "" && !strings.ContainsAny(boundText, " '") {
			return boundText
		}
	}
	return "'" + strings.ReplaceAll(boundText, "'", "''") + "'"
}

// PreviewEdits returns the statements as text with literal values. For display only.
func (session *Session) PreviewEdits(ctx context.Context, target core.EditTarget, changes []core.RowChange) ([]string, error) {
	prepared, err := session.prepareChanges(ctx, target, changes)
	if err != nil {
		return nil, err
	}
	statements := make([]string, len(prepared))
	for statementIndex, preparedStatement := range prepared {
		statements[statementIndex] = preparedStatement.Display
	}
	return statements, nil
}

// ApplyEdits runs the changes in one transaction (or one savepoint inside the
// tab's open transaction). Each update and delete must hit exactly one row;
// otherwise everything is rolled back.
func (session *Session) ApplyEdits(ctx context.Context, target core.EditTarget, changes []core.RowChange) (core.EditResult, error) {
	if session.connection.IsClosed() {
		return core.EditResult{}, core.ErrSessionLost
	}
	if session.readOnly {
		return core.EditResult{}, core.ErrReadOnlyProfile
	}
	transactionStatus := session.connection.PgConn().TxStatus()
	if transactionStatus == 'E' {
		return core.EditResult{}, fmt.Errorf("%w: the transaction is in a failed state; roll it back first", core.ErrEditFailed)
	}
	prepared, err := session.prepareChanges(ctx, target, changes)
	if err != nil {
		return core.EditResult{}, err
	}

	inUserTransaction := session.connection.PgConn().TxStatus() == 'T'
	beginSQL, commitSQL, rollbackSQL := "BEGIN", "COMMIT", "ROLLBACK"
	if inUserTransaction {
		beginSQL = "SAVEPOINT " + editSavepoint
		commitSQL = "RELEASE SAVEPOINT " + editSavepoint
		rollbackSQL = "ROLLBACK TO SAVEPOINT " + editSavepoint
	}
	rollBack := func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelCleanup()
		_, _ = session.connection.Exec(cleanupCtx, rollbackSQL, pgx.QueryExecModeSimpleProtocol)
		if inUserTransaction {
			_, _ = session.connection.Exec(cleanupCtx, "RELEASE SAVEPOINT "+editSavepoint, pgx.QueryExecModeSimpleProtocol)
		}
	}

	if _, err := session.connection.Exec(ctx, beginSQL, pgx.QueryExecModeSimpleProtocol); err != nil {
		return core.EditResult{}, fmt.Errorf("%w: %v", core.ErrEditFailed, err)
	}
	for _, preparedStatement := range prepared {
		commandTag, err := session.connection.Exec(ctx, preparedStatement.Statement, preparedStatement.Arguments...)
		if err != nil {
			rollBack()
			return core.EditResult{}, fmt.Errorf("%w: %s: %v (everything was rolled back)", core.ErrEditFailed, preparedStatement.Describe, err)
		}
		if commandTag.RowsAffected() != 1 {
			rollBack()
			return core.EditResult{}, fmt.Errorf("%w: %s affected %d rows, expected exactly 1 (everything was rolled back)",
				core.ErrEditFailed, preparedStatement.Describe, commandTag.RowsAffected())
		}
	}
	if _, err := session.connection.Exec(ctx, commitSQL, pgx.QueryExecModeSimpleProtocol); err != nil {
		rollBack()
		return core.EditResult{}, fmt.Errorf("%w: %v", core.ErrEditFailed, err)
	}
	return core.EditResult{Applied: len(prepared), InUserTransaction: inUserTransaction}, nil
}
