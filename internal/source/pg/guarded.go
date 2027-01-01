package pg

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
	"dbpad/internal/sqlsplit"
)

// guardedForbiddenNames are functions that act outside a read-only transaction: they open other connections, touch the
// server's files, stop other sessions, or run SQL given as text. Matched anywhere in the statement, also in strings.
var guardedForbiddenNames = []string{
	"dblink", "lo_import", "lo_export", "pg_read_file", "pg_read_binary_file", "pg_ls_", "pg_stat_file",
	"pg_terminate_backend", "pg_cancel_backend", "pg_reload_conf", "pg_rotate_logfile", "pg_promote", "pg_switch_wal",
	"pg_create_restore_point", "pg_logical_", "pg_replication_", "pg_create_", "pg_drop_", "pg_notify",
	"pg_advisory_", "pg_try_advisory_", "query_to_xml", "cursor_to_xml", "set_config",
}

// guardCleanupTimeout bounds the rollback after a guarded statement.
const guardCleanupTimeout = 5 * time.Second

// guardedStatement returns the single reading statement in text, or why it is refused.
func guardedStatement(text string) (string, error) {
	refuse := func(reason string) (string, error) { return "", fmt.Errorf("%w: %s", core.ErrGuardRefused, reason) }
	statements := sqlsplit.Split(text, sqlsplit.Postgres)
	if len(statements) != 1 {
		return refuse("send exactly one statement")
	}
	statement := statements[0].Text
	isShow := strings.EqualFold(sqlsplit.FirstKeyword(statement, sqlsplit.Postgres), "SHOW")
	if !isShow && !usesCursor(statement) {
		return refuse("only SELECT, WITH, VALUES, TABLE and SHOW statements that read data can run")
	}
	lowerStatement := strings.ToLower(statement)
	if strings.Contains(lowerStatement, `u&"`) {
		return refuse(`U&"…" names are not supported`)
	}
	for _, forbiddenName := range guardedForbiddenNames {
		if strings.Contains(lowerStatement, forbiddenName) {
			return refuse("the statement mentions " + forbiddenName)
		}
	}
	return statement, nil
}

// runGuarded runs one reading statement in its own READ ONLY transaction, which is always rolled back. Unlike
// default_transaction_read_only, a transaction's read-only mode cannot be lifted once a statement has run in it.
func (session *Session) runGuarded(ctx context.Context, request core.QueryRequest, sink core.ResultSink) (summary core.QuerySummary, err error) {
	statement, err := guardedStatement(request.SQL)
	if err != nil {
		return core.QuerySummary{}, err
	}
	if len(request.Params) > 0 {
		return core.QuerySummary{}, fmt.Errorf("%w: parameters are not supported", core.ErrGuardRefused)
	}
	if request.Guard.Timeout < time.Millisecond {
		return core.QuerySummary{}, fmt.Errorf("%w: a timeout is required", core.ErrGuardRefused)
	}
	if session.connection.PgConn().TxStatus() != 'I' {
		return core.QuerySummary{}, fmt.Errorf("%w: the session has an open transaction", core.ErrGuardRefused)
	}
	if _, err := session.connection.Exec(ctx, "BEGIN READ ONLY", pgx.QueryExecModeSimpleProtocol); err != nil {
		return core.QuerySummary{}, err
	}
	defer func() {
		if session.connection.IsClosed() {
			return
		}
		cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), guardCleanupTimeout)
		defer cancelCleanup()
		if _, rollbackErr := session.connection.Exec(cleanupCtx, "ROLLBACK", pgx.QueryExecModeSimpleProtocol); rollbackErr != nil && err == nil {
			err = rollbackErr
		}
	}()
	timeoutMillis := strconv.FormatInt(request.Guard.Timeout.Milliseconds(), 10)
	if _, err := session.connection.Exec(ctx, "SET LOCAL statement_timeout = "+timeoutMillis, pgx.QueryExecModeSimpleProtocol); err != nil {
		return core.QuerySummary{}, err
	}
	arguments := []any{pgx.QueryExecModeSimpleProtocol}
	if request.Guard.Explain {
		if !usesCursor(statement) {
			return core.QuerySummary{}, fmt.Errorf("%w: only queries have a plan", core.ErrGuardRefused)
		}
		return session.queryDirect(ctx, "EXPLAIN "+statement, arguments, request.RowCap, sink)
	}
	if usesCursor(statement) {
		return session.queryWithCursor(ctx, statement, arguments, request.RowCap, sink)
	}
	return session.queryDirect(ctx, statement, arguments, request.RowCap, sink)
}
