// Package pg is the Postgres module.
package pg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"dbpad/internal/core"
	"dbpad/internal/sqlsplit"
)

// Source holds the connection settings for one profile and database.
// Statements run in sessions (one dedicated connection per editor tab).
type Source struct {
	connectionConfig *pgx.ConnConfig
	readOnly         bool
}

var _ core.SQLSource = (*Source)(nil)
var _ core.ServerVersionSource = (*Source)(nil)

// Open is the core.Opener for Postgres. It checks the server is reachable.
func Open(ctx context.Context, profile core.Profile, password string, databaseOverride string) (core.Source, error) {
	connectionConfig, err := pgx.ParseConfig(connectionURL(profile, password, databaseOverride))
	if err != nil {
		return nil, err
	}
	connectionConfig.RuntimeParams["application_name"] = "dbpad"
	if profile.ReadOnly {
		// Guards against accidents only: a session can still override it
		// (SET default_transaction_read_only = off, BEGIN READ WRITE). Real
		// enforcement for prod needs a read-only database user.
		connectionConfig.RuntimeParams["default_transaction_read_only"] = "on"
	}
	probe, err := pgx.ConnectConfig(ctx, connectionConfig.Copy())
	if err != nil {
		return nil, err
	}
	_ = probe.Close(ctx)
	return &Source{connectionConfig: connectionConfig, readOnly: profile.ReadOnly}, nil
}

func connectionURL(profile core.Profile, password string, databaseOverride string) string {
	database := profile.Database
	if databaseOverride != "" {
		database = databaseOverride
	}
	port := profile.Port
	if port == 0 {
		port = 5432
	}
	// "prefer" (libpq, psql and DataGrip default): try SSL, fall back to plain
	// only if the server refuses. Servers that force SSL (e.g. RDS) then work
	// without the TLS toggle; TLS on makes SSL mandatory.
	sslMode := "prefer"
	if profile.TLS {
		sslMode = "require"
	}
	connection := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(profile.User, password),
		Host:     net.JoinHostPort(profile.Host, strconv.Itoa(port)),
		Path:     "/" + database,
		RawQuery: url.Values{"sslmode": {sslMode}, "connect_timeout": {"10"}}.Encode(),
	}
	return connection.String()
}

func (source *Source) Kind() core.Kind { return core.KindPostgres }

func (source *Source) Capabilities() []core.Capability {
	return []core.Capability{core.CapabilitySQL, core.CapabilitySchema, core.CapabilityEdit, core.CapabilityExplain, core.CapabilityImport}
}

func (source *Source) Close() error { return nil }

// OpenSession opens a dedicated connection.
func (source *Source) OpenSession(ctx context.Context) (core.SQLSession, error) {
	connection, err := pgx.ConnectConfig(ctx, source.connectionConfig.Copy())
	if err != nil {
		return nil, err
	}
	return &Session{connection: connection, readOnly: source.readOnly}, nil
}

// Session is one dedicated Postgres connection.
type Session struct {
	readOnly      bool
	connection    *pgx.Conn
	cursorCounter atomic.Int64
}

// Close closes the connection; the server rolls back any open transaction.
func (session *Session) Close() error {
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelClose()
	return session.connection.Close(closeCtx)
}

// Cancel sends a protocol cancel request for the running statement (what
// pg_cancel_backend does). The connection stays open.
func (session *Session) Cancel(ctx context.Context) error {
	return session.connection.PgConn().CancelRequest(ctx)
}

// Query runs one statement.
//
// Plain SELECT/VALUES/TABLE/WITH statements run through a cursor
// (DECLARE … ; FETCH cap+1), like psql's FETCH_COUNT: the server stops at the
// cap without cancelling anything, so an open transaction survives. Other
// statements run directly and their rows are read to the end, keeping at
// most the cap.
//
// Without parameters the simple protocol is used, so anything psql accepts
// works. With parameters, :name placeholders are bound by the server.
func (session *Session) Query(ctx context.Context, request core.QueryRequest, sink core.ResultSink) (core.QuerySummary, error) {
	summary, err := session.runStatement(ctx, request, sink)
	if !session.connection.IsClosed() {
		transactionStatus := session.connection.PgConn().TxStatus()
		summary.InTransaction = transactionStatus == 'T' || transactionStatus == 'E'
	}
	return summary, err
}

func (session *Session) runStatement(ctx context.Context, request core.QueryRequest, sink core.ResultSink) (core.QuerySummary, error) {
	if session.connection.IsClosed() {
		return core.QuerySummary{}, core.ErrSessionLost
	}
	if session.readOnly && overridesReadOnly(request.SQL) {
		return core.QuerySummary{}, core.ErrReadOnlyOverride
	}
	if request.Guard != nil {
		return session.runGuarded(ctx, request, sink)
	}
	statementText := request.SQL
	arguments := []any{pgx.QueryExecModeSimpleProtocol}
	if len(request.Params) > 0 {
		var boundArguments []any
		var err error
		statementText, boundArguments, err = BindNamedParameters(request.SQL, request.Params)
		if err != nil {
			return core.QuerySummary{}, err
		}
		arguments = boundArguments
	}

	var summary core.QuerySummary
	var err error
	if usesCursor(statementText) && session.connection.PgConn().TxStatus() != 'E' {
		summary, err = session.queryWithCursor(ctx, statementText, arguments, request.RowCap, sink)
	} else {
		summary, err = session.queryDirect(ctx, statementText, arguments, request.RowCap, sink)
	}
	if err != nil && session.connection.IsClosed() {
		return summary, fmt.Errorf("%w (%v)", core.ErrSessionLost, err)
	}
	return summary, err
}

// overridesReadOnly reports statements that would switch a read-only
// session to read-write. It is an accident guard, not a security boundary
// (set_config() with a string argument still gets through); prod needs a
// read-only database user.
func overridesReadOnly(statement string) bool {
	return sqlsplit.ContainsKeyword(statement, sqlsplit.Postgres, "DEFAULT_TRANSACTION_READ_ONLY", "TRANSACTION_READ_ONLY", "WRITE")
}

// usesCursor reports whether a statement can run as DECLARE … CURSOR FOR.
func usesCursor(statement string) bool {
	switch strings.ToUpper(sqlsplit.FirstKeyword(statement, sqlsplit.Postgres)) {
	case "SELECT", "VALUES", "TABLE":
		return !sqlsplit.ContainsKeyword(statement, sqlsplit.Postgres, "INTO")
	case "WITH":
		return !sqlsplit.ContainsKeyword(statement, sqlsplit.Postgres, "INSERT", "UPDATE", "DELETE", "MERGE", "INTO")
	}
	return false
}

func (session *Session) queryWithCursor(ctx context.Context, statementText string, arguments []any, rowCap int, sink core.ResultSink) (core.QuerySummary, error) {
	ownTransaction := session.connection.PgConn().TxStatus() == 'I'
	cursorName := "dbpad_cursor_" + strconv.FormatInt(session.cursorCounter.Add(1), 10)
	finish := func(failed bool) {
		if !ownTransaction {
			return
		}
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelCleanup()
		if failed {
			_, _ = session.connection.Exec(cleanupCtx, "ROLLBACK", pgx.QueryExecModeSimpleProtocol)
		}
	}

	// FETCH reports TableOID 0 for every column (it is a utility statement), so
	// the column provenance comes from describing the original statement.
	statementDescription, err := session.connection.PgConn().Prepare(ctx, "", statementText, nil)
	if err != nil {
		return core.QuerySummary{}, err
	}
	if ownTransaction {
		if _, err := session.connection.Exec(ctx, "BEGIN", pgx.QueryExecModeSimpleProtocol); err != nil {
			return core.QuerySummary{}, err
		}
	}
	if _, err := session.connection.Exec(ctx, "DECLARE "+cursorName+" NO SCROLL CURSOR FOR "+statementText, arguments...); err != nil {
		finish(true)
		return core.QuerySummary{}, err
	}
	rows, err := session.connection.Query(ctx, "FETCH FORWARD "+strconv.Itoa(rowCap+1)+" FROM "+cursorName, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		finish(true)
		return core.QuerySummary{}, err
	}
	summary, err := streamRows(rows, rowCap, session.connection, statementDescription.Fields, sink)
	if err != nil {
		finish(true)
		return summary, err
	}
	if _, err := session.connection.Exec(ctx, "CLOSE "+cursorName, pgx.QueryExecModeSimpleProtocol); err != nil {
		finish(true)
		return summary, err
	}
	if ownTransaction {
		if _, err := session.connection.Exec(ctx, "COMMIT", pgx.QueryExecModeSimpleProtocol); err != nil {
			finish(true)
			return summary, err
		}
	}
	summary.RowsAffected = 0
	return summary, nil
}

func (session *Session) queryDirect(ctx context.Context, statementText string, arguments []any, rowCap int, sink core.ResultSink) (core.QuerySummary, error) {
	rows, err := session.connection.Query(ctx, statementText, arguments...)
	if err != nil {
		return core.QuerySummary{}, err
	}
	summary, err := streamRows(rows, rowCap, session.connection, nil, sink)
	if err != nil {
		return summary, err
	}
	summary.RowsAffected = rows.CommandTag().RowsAffected()
	return summary, nil
}

// streamRows sends up to rowCap rows to sink in batches, reads (and drops)
// any further rows so the connection stays usable, and closes rows.
// describedFields, when set, supplies the column provenance (table OID and
// column number) that the rows' own descriptions lack (cursor FETCH).
func streamRows(rows pgx.Rows, rowCap int, connection *pgx.Conn, describedFields []pgconn.FieldDescription, sink core.ResultSink) (core.QuerySummary, error) {
	defer rows.Close()
	summary := core.QuerySummary{}
	fieldDescriptions := rows.FieldDescriptions()
	if len(fieldDescriptions) > 0 {
		summary.HasResultSet = true
		columns := make([]core.Column, len(fieldDescriptions))
		for index, fieldDescription := range fieldDescriptions {
			columns[index] = core.Column{Name: fieldDescription.Name, Type: typeName(connection, fieldDescription),
				SourceTableOID: fieldDescription.TableOID, SourceColumnNumber: int16(fieldDescription.TableAttributeNumber)}
			if index < len(describedFields) && len(describedFields) == len(fieldDescriptions) {
				columns[index].SourceTableOID = describedFields[index].TableOID
				columns[index].SourceColumnNumber = int16(describedFields[index].TableAttributeNumber)
			}
		}
		if err := sink.Columns(columns); err != nil {
			return summary, err
		}
	}

	rowBatch := make([][]any, 0, core.RowBatchSize)
	for rows.Next() {
		if summary.RowsReturned >= rowCap {
			summary.Truncated = true
			continue // drain without decoding
		}
		rowValues, err := rows.Values()
		if err != nil {
			return summary, err
		}
		rowBatch = append(rowBatch, core.NormalizeRow(rowValues))
		summary.RowsReturned++
		if len(rowBatch) == core.RowBatchSize {
			if err := sink.Rows(rowBatch); err != nil {
				return summary, err
			}
			rowBatch = make([][]any, 0, core.RowBatchSize)
		}
	}
	if len(rowBatch) > 0 {
		if err := sink.Rows(rowBatch); err != nil {
			return summary, err
		}
	}
	rows.Close()
	return summary, rows.Err()
}

func typeName(connection *pgx.Conn, fieldDescription pgconn.FieldDescription) string {
	if registeredType, known := connection.TypeMap().TypeForOID(fieldDescription.DataTypeOID); known {
		return registeredType.Name
	}
	return strconv.FormatUint(uint64(fieldDescription.DataTypeOID), 10)
}

// IsQueryCanceled reports a server-side cancel (SQLSTATE 57014).
func IsQueryCanceled(err error) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == "57014"
}
