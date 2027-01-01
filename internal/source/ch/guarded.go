package ch

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"

	"dbpad/internal/core"
	"dbpad/internal/sqlsplit"
)

// guardedKeywords start the statements a guarded request can run.
var guardedKeywords = map[string]bool{
	"SELECT": true, "WITH": true, "SHOW": true, "DESCRIBE": true, "DESC": true, "EXISTS": true, "EXPLAIN": true,
}

// outsideFunctionCall matches a call of a function that reaches outside the server: readonly=2 still allows them, so
// url('http://…') could send data away. The name may be quoted, and comments may stand before the parenthesis.
var outsideFunctionCall = regexp.MustCompile(`(?is)\b(url|urlCluster|remote|remoteSecure|file|fileCluster|executable|input|` +
	`s3|s3Cluster|gcs|oss|cosn|azureBlobStorage\w*|hdfs|hdfsCluster|hive|hudi\w*|iceberg\w*|deltaLake\w*|paimon\w*|` +
	`ytsaurus|arrowFlight|postgresql|mysql|mongodb|redis|sqlite|odbc|jdbc|reverseDNSQuery|catboostEvaluate)` +
	"[`\"]?" + `\s*(?:(?:/\*.*?\*/|--[^\n]*\n|#[^\n]*\n)\s*)*\(`)

// The scanner and the server read these differently, which could hide a clause from the checks below.
var (
	heredocQuote  = regexp.MustCompile(`\$\w*\$`)
	nestedComment = regexp.MustCompile(`(?s)/\*(?:[^*]|\*[^/])*?/\*`)
)

// On a server with very many tables, reading these for more than a few tables takes long and loads the server.
var (
	catalogRead = regexp.MustCompile("(?i)(?:\\b(?:from|join)|,)\\s*[`\"]?(system|information_schema)[`\"]?\\s*\\.\\s*[`\"]?" +
		"(tables|columns|parts|parts_columns|detached_parts|data_skipping_indices|projections|projection_parts|projection_parts_columns|replicas|views|statistics|key_column_usage)\\b")
	namesDatabase = regexp.MustCompile("(?i)\\b(?:database|table_schema)[`\"]?\\s*(?:=|in\\s*\\()")
	namesTable    = regexp.MustCompile("(?i)\\b(?:name|table|table_name)[`\"]?\\s*(?:=|in\\s*\\()")
)

// checkGuarded returns why a guarded request is refused, or nil.
func checkGuarded(request core.QueryRequest) error {
	refuse := func(reason string) error { return fmt.Errorf("%w: %s", core.ErrGuardRefused, reason) }
	statement := request.SQL
	switch {
	case request.Guard.Timeout <= 0:
		return refuse("a timeout is required")
	case len(request.Params) > 0:
		return refuse("parameters are not supported")
	case heredocQuote.MatchString(statement):
		return refuse("$…$ quoted strings are not supported")
	case nestedComment.MatchString(statement):
		return refuse("nested comments are not supported")
	case sqlsplit.HidesFromClickHouseScan(statement):
		return refuse("use plain spaces and straight quotes, and no backslash in a quoted name")
	case len(sqlsplit.Split(statement, sqlsplit.ClickHouse)) != 1:
		return refuse("send exactly one statement")
	case !guardedKeywords[strings.ToUpper(sqlsplit.FirstKeyword(statement, sqlsplit.ClickHouse))]:
		return refuse("only SELECT, WITH, SHOW, DESCRIBE, EXISTS and EXPLAIN statements can run")
	case sqlsplit.ContainsKeyword(statement, sqlsplit.ClickHouse, "SETTINGS"):
		return refuse("SETTINGS is not supported (quote a column or table of that name with backticks)")
	case sqlsplit.ContainsKeyword(statement, sqlsplit.ClickHouse, "OUTFILE"):
		return refuse("INTO OUTFILE is not supported")
	}
	if firstKeyword := strings.ToUpper(sqlsplit.FirstKeyword(statement, sqlsplit.ClickHouse)); request.Guard.Explain && firstKeyword != "SELECT" && firstKeyword != "WITH" {
		return refuse("only queries have a plan")
	}
	if catalog := catalogRead.FindStringSubmatch(statement); catalog != nil && !(namesDatabase.MatchString(statement) && namesTable.MatchString(statement)) {
		return refuse(fmt.Sprintf("reading %s.%s for many tables is very slow on large servers; find tables with list_tables and its search, "+
			"see one with describe_table, or compare both the database and the table name with = or IN", catalog[1], catalog[2]))
	}
	if outsideCall := outsideFunctionCall.FindStringSubmatch(statement); outsideCall != nil {
		return refuse(outsideCall[1] + "() reaches outside the database")
	}
	return nil
}

// addGuardSettings adds the limits the server enforces.
func (session *Session) addGuardSettings(querySettings clickhouse.Settings, guard *core.QueryGuard) {
	querySettings["max_execution_time"] = int(math.Ceil(guard.Timeout.Seconds()))
	querySettings["timeout_overflow_mode"] = "throw"
	if guard.MaxRowsToRead > 0 {
		querySettings["max_rows_to_read"] = guard.MaxRowsToRead
		querySettings["read_overflow_mode"] = "throw"
	}
	if !session.source.readOnly {
		querySettings["readonly"] = 2
	}
}
