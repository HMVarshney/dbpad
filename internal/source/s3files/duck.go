package s3files

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"dbpad/internal/core"
	"dbpad/internal/sqlengine"
	"dbpad/internal/sqlsplit"
)

// duckMemory bounds what DuckDB may hold; past it a statement fails instead of filling the Mac's memory.
const duckMemory = "2GB"

// duckIdle is how long DuckDB stays loaded after its last statement: it keeps the memory it used until it is closed.
const duckIdle = 2 * time.Minute

// smallTableBytes (smallCompressedBytes when a file is compressed) is the most a CSV or TSV table may weigh to have its
// columns typed from all of its data, so a late odd value does not fail.
const (
	smallTableBytes      = 8 << 20
	smallCompressedBytes = 1 << 20
)

// csvOptions: with its defaults read_csv silently drops the header and rows of uneven files (null_padding, quote and
// escape keep them) and rows that start with "#", which it takes for comments (comment); and null_padding with the
// parallel reader splits rows on quoted line breaks (parallel=false).
const csvOptions = `quote='"', escape='"', comment='', null_padding=true, parallel=false`

// csvMacroOptions adds the read size: on a 60 MB CSV over S3 the first 501 rows cost 33.6 MB with the default buffer and
// 8.4 MB with this one (4 MB reads less but makes whole-file scans about 3x slower than the default).
const csvMacroOptions = csvOptions + ", buffer_size=8388608, union_by_name=true"

// tableMacros are how text files are read: a replacement scan cannot pass options, only the name of a table function.
// JSON is always typed from all of its data: from a sample, a key that first appears later is silently left out.
var tableMacros = []string{
	"CREATE MACRO dbpad_csv(files) AS TABLE SELECT * FROM read_csv(files, " + csvMacroOptions + ")",
	"CREATE MACRO dbpad_csv_small(files) AS TABLE SELECT * FROM read_csv(files, " + csvMacroOptions + ", sample_size=-1)",
	// the delimiter is given: left to guess, DuckDB splits a TSV on the commas inside its cells
	`CREATE MACRO dbpad_tsv(files) AS TABLE SELECT * FROM read_csv(files, delim='\t', ` + csvMacroOptions + ")",
	`CREATE MACRO dbpad_tsv_small(files) AS TABLE SELECT * FROM read_csv(files, delim='\t', ` + csvMacroOptions + ", sample_size=-1)",
	"CREATE MACRO dbpad_json(files) AS TABLE SELECT * FROM read_json(files, union_by_name=true, sample_size=-1)",
}

func createTableMacros(ctx context.Context, database *sql.DB) error {
	for _, macro := range tableMacros {
		if _, err := database.ExecContext(ctx, macro); err != nil {
			return err
		}
	}
	return nil
}

// readerName is the table function that reads the files of a name.
func readerName(found resolved) string {
	switch found.format {
	case formatJSON:
		return "dbpad_json"
	case formatCSV, formatTSV:
		name, limit, total := "dbpad_"+string(found.format), int64(smallTableBytes), int64(0)
		for _, file := range found.files {
			total += file.Size
			if kindOf(file.Key).compressed {
				limit = smallCompressedBytes
			}
		}
		if total <= limit {
			name += "_small"
		}
		return name
	}
	return "read_parquet"
}

// csvError shortens DuckDB's CSV errors, which are a page of settings and suggestions (some of which would hide bad
// data), to the line, what is wrong with it and what to do. Other errors come back as they are.
func csvError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	// a file whose layout cannot be worked out: the file and that it failed, without the settings tried
	if before, _, found := strings.Cut(message, "\nThe search space used was:"); found && strings.Contains(before, "Error when sniffing file") {
		return errors.New(before)
	}
	start := strings.Index(message, "CSV Error on Line: ")
	if start < 0 {
		return err
	}
	block := message[start:]
	for _, end := range []string{"\n\n", "\nPossible"} {
		if cut := strings.Index(block, end); cut >= 0 {
			block = block[:cut]
		}
	}
	short, rest, _ := strings.Cut(block, "\n")
	original, reason := "", rest
	if last := strings.LastIndexByte(rest, '\n'); last >= 0 {
		original, reason = rest[:last], rest[last+1:]
	}
	address := "s3://bucket/path"
	if _, after, found := strings.Cut(message, "\n  file = "); found {
		address, _, _ = strings.Cut(after, "\n")
		address = strings.TrimSpace(address)
		short += " of " + address
	}
	if original = strings.TrimSpace(strings.TrimPrefix(original, "Original Line: ")); original != "" {
		short += "\nLine: " + firstLine(original)
	}
	short += "\n" + reason
	read := "read_csv(" + quoteLiteral(address) + ", "
	options := csvOptions
	if kindOf(address).format == formatTSV {
		options = `delim='\t', ` + options // as the table reads it: left to guess, DuckDB splits on commas inside cells
	}
	switch {
	case strings.Contains(reason, "Error when converting column"):
		short += "\nTo see the values as text, query it in a console with `" + read + "all_varchar=true, " + options + ")`."
	case strings.Contains(reason, "Expected Number of Columns"):
		short += "\nThat line has more fields than the columns found above it, so the file has to be fixed; to see its raw lines, query it in a console with `" +
			read + `delim='\x01', quote='', escape='', header=false, columns={'line':'VARCHAR'})` + "`."
	case strings.Contains(reason, "not utf-8 encoded"):
		short += "\nIf the file is Latin-1, query it in a console with `" + read + "encoding='latin-1', " + options + ")`."
	}
	return errors.New(short)
}

// duckEngine runs statements in an in-memory DuckDB that reads the bucket through its httpfs extension.
type duckEngine struct {
	source *Source

	mutex     sync.Mutex
	connector *duckdb.Connector
	database  *sql.DB
	// secretFor is the access key the DuckDB secret was last made from; temporary AWS keys change.
	secretFor string
	// running counts statements in flight; unload closes DuckDB once none has run for duckIdle.
	running int
	unload  *time.Timer

	// readsMutex guards the two maps below; it is never held while DuckDB runs.
	readsMutex sync.Mutex
	// checkedColumns are the columns of a large CSV or TSV table whose later values DuckDB could cut short (by tableKey).
	checkedColumns map[string][]sampledColumn
	// typedFromAll are the large tables whose sample turned out wrong: their types come from all of their data.
	typedFromAll map[string]bool
}

// sampledColumn is a column of a large table and the type its first rows gave it: BIGINT or DATE.
type sampledColumn struct{ name, typ string }

// wholeValues are the texts that a type holds without loss.
var wholeValues = map[string]string{"BIGINT": `\s*[+-]?[0-9]+\s*`, "DATE": `\s*[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}\s*`}

// sampleWrong starts the error of a value that its column's sampled type would have cut short; the table's key follows.
const sampleWrong = "dbpad-sample-wrong "

// tableKey names the exact files of a table: a changed file is another table. It has no spaces or quotes.
func tableKey(found resolved) string {
	hash := sha256.New()
	for _, file := range found.files {
		fmt.Fprintf(hash, "%s\x00%s\x00%s\x00", found.bucket, file.Key, file.Version)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// reading is the table function call that reads the files of a name, with its one argument (a list or a text).
func (engine *duckEngine) reading(ctx context.Context, found resolved) (function string, argument any, err error) {
	urls := make([]string, len(found.files))
	for index, file := range found.files {
		urls[index] = "s3://" + found.bucket + "/" + file.Key
	}
	function = readerName(found)
	if function != "dbpad_csv" && function != "dbpad_tsv" {
		return function, urls, nil
	}
	key := tableKey(found)
	engine.readsMutex.Lock()
	fromAll := engine.typedFromAll[key]
	columns, known := engine.checkedColumns[key]
	engine.readsMutex.Unlock()
	if fromAll {
		return function + "_small", urls, nil
	}
	if !known {
		if columns, err = engine.columnsToCheck(ctx, function, urls, found.partitions); err != nil {
			return "", nil, err
		}
		engine.readsMutex.Lock()
		if engine.checkedColumns == nil {
			engine.checkedColumns = map[string][]sampledColumn{}
		}
		engine.checkedColumns[key] = columns
		engine.readsMutex.Unlock()
	}
	if len(columns) == 0 {
		return function, urls, nil
	}
	return "query", checkedRead(function, urls, columns, key), nil
}

// columnsToCheck lists the whole-number and date columns of DuckDB's sample; folder columns are not in the files.
func (engine *duckEngine) columnsToCheck(ctx context.Context, function string, urls, partitions []string) ([]sampledColumn, error) {
	engine.mutex.Lock()
	database := engine.database
	engine.mutex.Unlock()
	if database == nil {
		return nil, errors.New("DuckDB is not running")
	}
	rows, err := database.QueryContext(ctx, "SELECT column_name, column_type FROM (DESCRIBE SELECT * FROM "+function+"("+listLiteral(urls)+")) WHERE column_type IN ('BIGINT', 'DATE')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, dates := []sampledColumn{}, []sampledColumn{}
	for rows.Next() {
		var column sampledColumn
		if err := rows.Scan(&column.name, &column.typ); err != nil {
			return nil, err
		}
		switch {
		case slices.Contains(partitions, column.name):
		case column.typ == "DATE":
			dates = append(dates, column)
		default:
			columns = append(columns, column)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// DuckDB refuses a late time in dates written another way (25/01/2026) itself, and only it knows how to read those
	for _, date := range dates {
		var otherStyle bool
		statement := fmt.Sprintf("SELECT coalesce(bool_or(NOT regexp_full_match(%[1]s, '%[2]s')), false) FROM (SELECT %[1]s FROM %[3]s WHERE trim(%[1]s) <> '' LIMIT 100)",
			quoteName(date.name), wholeValues[date.typ], readAsText(function, urls, []sampledColumn{date}))
		if err := database.QueryRowContext(ctx, statement).Scan(&otherStyle); err != nil {
			return nil, err
		}
		if !otherStyle {
			columns = append(columns, date)
		}
	}
	return columns, nil
}

// readAsText reads the files with the given columns left as text.
func readAsText(function string, urls []string, columns []sampledColumn) string {
	types := make([]string, len(columns))
	for index, column := range columns {
		types[index] = quoteLiteral(column.name) + ": 'VARCHAR'"
	}
	options := csvMacroOptions
	if function == "dbpad_tsv" {
		options = `delim='\t', ` + options
	}
	return "read_csv(" + listLiteral(urls) + ", types={" + strings.Join(types, ", ") + "}, " + options + ")"
}

// checkedRead reads the columns as text and converts them itself: DuckDB would silently round a later 1.5 to 2, and cut
// the time off a later 2026-01-02 10:30.
func checkedRead(function string, urls []string, columns []sampledColumn, key string) string {
	checks := make([]string, len(columns))
	for index, column := range columns {
		checks[index] = fmt.Sprintf("CASE WHEN trim(%[1]s) = '' THEN NULL WHEN %[1]s IS NULL OR regexp_full_match(%[1]s, '%[2]s') THEN CAST(%[1]s AS %[3]s) ELSE error('%[4]s%[5]s') END AS %[1]s",
			quoteName(column.name), wholeValues[column.typ], column.typ, sampleWrong, key)
	}
	return "SELECT * REPLACE (" + strings.Join(checks, ", ") + ") FROM " + readAsText(function, urls, columns)
}

func listLiteral(texts []string) string {
	literals := make([]string, len(texts))
	for index, text := range texts {
		literals[index] = quoteLiteral(text)
	}
	return "[" + strings.Join(literals, ", ") + "]"
}

// sampleFailed reports whether a statement failed on a value the sample did not foresee; if so, the tables that were
// sampled are read with types from all of their data from now on, and the statement is worth one more try.
func (engine *duckEngine) sampleFailed(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	engine.readsMutex.Lock()
	defer engine.readsMutex.Unlock()
	if engine.typedFromAll == nil {
		engine.typedFromAll = map[string]bool{}
	}
	if _, after, found := strings.Cut(message, sampleWrong); found && len(after) >= sha256.Size*2 {
		key := after[:sha256.Size*2]
		again := !engine.typedFromAll[key]
		engine.typedFromAll[key] = true
		return again
	}
	// DuckDB's own conversion error names a file, not the table: every sampled table is typed anew
	again := false
	if strings.Contains(message, "Error when converting column") {
		for key := range engine.checkedColumns {
			again = again || !engine.typedFromAll[key]
			engine.typedFromAll[key] = true
		}
	}
	return again
}

// run locates the tables of a statement and runs it, again when a large table's sample turned out wrong. The driver
// builds the whole result before it hands rows over, so nothing has been shown by then.
func (engine *duckEngine) run(ctx context.Context, database *sql.DB, statement string, finish func(located string) string) (*sql.Rows, error) {
	for {
		located, err := engine.located(ctx, statement)
		if err != nil {
			return nil, err
		}
		rows, err := database.QueryContext(ctx, finish(located))
		if err == nil {
			return rows, nil
		}
		if ctx.Err() != nil || !engine.sampleFailed(err) {
			return nil, csvError(err)
		}
	}
}

// readKeywords start the statements an S3 connection accepts; wrapKeywords those that get the row cap as a LIMIT.
var (
	readKeywords = map[string]bool{"SELECT": true, "WITH": true, "FROM": true, "VALUES": true, "TABLE": true, "DESCRIBE": true, "DESC": true, "SHOW": true, "SUMMARIZE": true, "EXPLAIN": true, "PIVOT": true, "UNPIVOT": true}
	wrapKeywords = map[string]bool{"SELECT": true, "WITH": true, "FROM": true, "VALUES": true, "TABLE": true}
	// writeKeywords are what an EXPLAIN ANALYZE or DESCRIBE could smuggle in.
	writeKeywords = []string{"COPY", "INSERT", "UPDATE", "DELETE", "CREATE", "DROP", "ALTER", "ATTACH", "DETACH", "INSTALL", "LOAD", "EXPORT", "IMPORT", "CALL", "SET", "RESET", "PRAGMA", "TRUNCATE", "MERGE"}
)

func quoteLiteral(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

func quoteName(text string) string { return `"` + strings.ReplaceAll(text, `"`, `""`) + `"` }

// extensionFolder keeps DuckDB's downloaded S3 extension inside dbpad's own folder.
func extensionFolder() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	folder := filepath.Join(base, "dbpad", "duckdb-extensions")
	return folder, os.MkdirAll(folder, 0o700)
}

// use hands out DuckDB for one statement; done must be called when the statement is over.
func (engine *duckEngine) use(ctx context.Context) (database *sql.DB, done func(), err error) {
	engine.mutex.Lock()
	defer engine.mutex.Unlock()
	if database, err = engine.open(ctx); err != nil {
		return nil, nil, err
	}
	if engine.unload != nil {
		engine.unload.Stop()
	}
	engine.running++
	return database, func() {
		engine.mutex.Lock()
		defer engine.mutex.Unlock()
		if engine.running--; engine.running == 0 {
			engine.unload = time.AfterFunc(duckIdle, func() {
				engine.mutex.Lock()
				defer engine.mutex.Unlock()
				if engine.running == 0 {
					_ = engine.shut()
				}
			})
		}
	}, nil
}

// open starts DuckDB on first use: browsing folders never needs it. The caller holds the mutex.
func (engine *duckEngine) open(ctx context.Context) (*sql.DB, error) {
	if engine.database == nil {
		connector, err := duckdb.NewConnector("", func(driver.ExecerContext) error { return nil })
		if err != nil {
			return nil, err
		}
		// an unknown table name is a path under the connection's folder
		duckdb.RegisterReplacementScan(connector, engine.replace)
		database := sql.OpenDB(connector)
		folder, err := extensionFolder()
		if err == nil {
			_, err = database.ExecContext(ctx, "SET extension_directory = "+quoteLiteral(folder))
		}
		for _, setup := range []string{"INSTALL httpfs", "LOAD httpfs", "SET memory_limit = '" + duckMemory + "'", "SET autoinstall_known_extensions = false",
			"SET parquet_metadata_cache = true", "SET enable_http_metadata_cache = true"} {
			if err == nil {
				if _, err = database.ExecContext(ctx, setup); err != nil && strings.HasPrefix(setup, "INSTALL") {
					err = fmt.Errorf("DuckDB could not download its S3 extension (this happens once and needs internet access): %w", err)
				}
			}
		}
		if err == nil {
			err = createTableMacros(ctx, database)
		}
		if err != nil {
			_ = database.Close()
			return nil, err
		}
		engine.connector, engine.database = connector, database
	}
	// the secret follows the AWS login: temporary keys are replaced when they change
	credentials, err := engine.source.credentials.Retrieve(ctx)
	if err != nil {
		return nil, engine.source.explain(err)
	}
	if engine.secretFor == credentials.AccessKeyID+credentials.SessionToken {
		return engine.database, nil
	}
	secret := []string{"TYPE s3", "KEY_ID " + quoteLiteral(credentials.AccessKeyID), "SECRET " + quoteLiteral(credentials.SecretAccessKey), "REGION " + quoteLiteral(engine.source.region)}
	if credentials.SessionToken != "" {
		secret = append(secret, "SESSION_TOKEN "+quoteLiteral(credentials.SessionToken))
	}
	if engine.source.endpoint != "" {
		secret = append(secret, "ENDPOINT "+quoteLiteral(engine.source.endpoint), "URL_STYLE 'path'", fmt.Sprintf("USE_SSL %t", !engine.source.plainHTTP))
	}
	if _, err := engine.database.ExecContext(ctx, "CREATE OR REPLACE SECRET dbpad_s3 ("+strings.Join(secret, ", ")+")"); err != nil {
		return nil, errors.New("DuckDB did not accept the AWS credentials") // the statement holds the secret: never echo the error
	}
	if engine.secretFor == "" {
		// from here on statements reach S3 and the system's certificates, nothing else on this Mac
		readable := "s3://"
		if engine.source.confined {
			readable += engine.source.bucket + "/" + engine.source.prefix
			// an address may not name another server; set explicitly, it cannot be turned on again
			if _, err := engine.database.ExecContext(ctx, "SET s3_enable_deprecated_url_parameters = false"); err != nil {
				return nil, err
			}
		}
		for _, lock := range []string{"SET allowed_directories = [" + quoteLiteral(readable) + "]", "SET allowed_paths = [" + certificateFiles() + "]", "SET enable_external_access = false"} {
			if _, err := engine.database.ExecContext(ctx, lock); err != nil {
				return nil, err
			}
		}
	}
	engine.secretFor = credentials.AccessKeyID + credentials.SessionToken
	return engine.database, nil
}

// certificateFiles lists the certificate bundles of this system that exist, as SQL literals.
func certificateFiles() string {
	var found []string
	for _, path := range []string{"/etc/ssl/cert.pem", "/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/ca-bundle.pem"} {
		if _, err := os.Stat(path); err == nil {
			found = append(found, quoteLiteral(path))
		}
	}
	return strings.Join(found, ", ")
}

// replace turns a table name DuckDB does not know into a read of the files it stands for.
func (engine *duckEngine) replace(tableName string) (string, []any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	found, err := engine.source.files(ctx, tableName)
	if err != nil {
		return "", nil, err
	}
	function, argument, err := engine.reading(ctx, found)
	if err != nil {
		return "", nil, err
	}
	return function, []any{argument}, nil
}

// located rewrites file-like table names into reads of their S3 addresses: DuckDB would look for them on the local disk.
// It fails when a name says it is a table file of this bucket and cannot be read as one.
func (engine *duckEngine) located(ctx context.Context, statement string) (string, error) {
	tables := sqlengine.QuotedTables(statement)
	for index := len(tables) - 1; index >= 0; index-- {
		table := tables[index]
		if !strings.ContainsAny(table.Name, "/.*?") {
			continue
		}
		found, err := engine.source.files(ctx, table.Name)
		if err != nil {
			if kindOf(table.Name).format != "" {
				return "", err
			}
			continue // not a path of this bucket: DuckDB gets the statement as written
		}
		function, argument, err := engine.reading(ctx, found)
		if err != nil {
			return "", csvError(err)
		}
		literal := ""
		switch typed := argument.(type) {
		case string:
			literal = quoteLiteral(typed)
		case []string:
			literal = listLiteral(typed)
		}
		statement = statement[:table.Start] + function + "(" + literal + ")" + statement[table.End:]
	}
	return statement, nil
}

func (engine *duckEngine) close() error {
	engine.mutex.Lock()
	defer engine.mutex.Unlock()
	return engine.shut()
}

// shut closes DuckDB, which frees its memory; the next statement starts it again. The caller holds the mutex.
func (engine *duckEngine) shut() error {
	if engine.database == nil {
		return nil
	}
	err := engine.database.Close()
	engine.database, engine.connector, engine.secretFor = nil, nil, ""
	return err
}

func (engine *duckEngine) columns(ctx context.Context, path string) ([]core.ColumnDescription, error) {
	database, done, err := engine.use(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := engine.run(ctx, database, "DESCRIBE SELECT * FROM "+quoteName(path), func(located string) string { return located })
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := []core.ColumnDescription{}
	for rows.Next() {
		var name, typ string
		var rest [4]any
		if err := rows.Scan(&name, &typ, &rest[0], &rest[1], &rest[2], &rest[3]); err != nil {
			return nil, err
		}
		typ = strings.ReplaceAll(typ, "TIMESTAMP WITH TIME ZONE", "TIMESTAMPTZ") // the sidebar is narrow
		columns = append(columns, core.ColumnDescription{Name: name, Type: typ, Nullable: true, Ordinal: len(columns) + 1})
	}
	return columns, csvError(rows.Err())
}

// checkReadOnly refuses everything that is not a read: DuckDB itself could write to S3.
func checkReadOnly(statement string) (keyword string, err error) {
	if len(sqlsplit.Split(statement, sqlsplit.Postgres)) > 1 {
		return "", errors.New("run one statement at a time on an S3 connection")
	}
	keyword = strings.ToUpper(sqlsplit.FirstKeyword(statement, sqlsplit.Postgres))
	if !readKeywords[keyword] {
		return "", fmt.Errorf("S3 connections are read-only: a statement must start with SELECT, WITH, FROM, VALUES, DESCRIBE, SHOW, SUMMARIZE or EXPLAIN, not %q", keyword)
	}
	if !wrapKeywords[keyword] && sqlsplit.ContainsKeyword(statement, sqlsplit.Postgres, writeKeywords...) {
		return "", errors.New("S3 connections are read-only: this statement would run a command that changes something")
	}
	return keyword, nil
}

func (engine *duckEngine) query(ctx context.Context, statement string, rowCap int, sink core.ResultSink) (core.QuerySummary, error) {
	keyword, err := checkReadOnly(statement)
	if err != nil {
		return core.QuerySummary{}, err
	}
	database, done, err := engine.use(ctx)
	if err != nil {
		return core.QuerySummary{}, err
	}
	defer done()
	rows, err := engine.run(ctx, database, statement, func(located string) string {
		if !wrapKeywords[keyword] {
			return located
		}
		// DuckDB's driver builds the whole result before handing rows over, so the row cap has to be in the statement
		if parts := sqlsplit.Split(located, sqlsplit.Postgres); len(parts) == 1 {
			located = parts[0].Text // without the ";" and whatever comment follows it
		}
		return fmt.Sprintf("SELECT * FROM (\n%s\n) LIMIT %d", located, rowCap+1)
	})
	if err != nil {
		return core.QuerySummary{}, err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return core.QuerySummary{}, err
	}
	columns := make([]core.Column, len(types))
	for index, typ := range types {
		columns[index] = core.Column{Name: typ.Name(), Type: typ.DatabaseTypeName()}
	}
	summary := core.QuerySummary{HasResultSet: true}
	if err := sink.Columns(columns); err != nil {
		return summary, err
	}
	batch := make([][]any, 0, core.RowBatchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := sink.Rows(batch)
		batch = make([][]any, 0, core.RowBatchSize)
		return err
	}
	targets := make([]any, len(columns))
	for rows.Next() {
		if summary.RowsReturned >= rowCap {
			summary.Truncated = true
			break
		}
		cells := make([]any, len(columns))
		for index := range cells {
			targets[index] = &cells[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return summary, csvError(err)
		}
		for index, cell := range cells {
			cells[index] = duckValue(cell, columns[index].Type)
		}
		batch = append(batch, cells)
		summary.RowsReturned++
		if len(batch) == core.RowBatchSize {
			if err := flush(); err != nil {
				return summary, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return summary, csvError(err)
	}
	return summary, flush()
}

// duckValue makes a value DuckDB's driver returned safe for the grid: dates and times as text, the rest as core does.
func duckValue(value any, typeName string) any {
	switch typed := value.(type) {
	case time.Time:
		switch {
		case typeName == "DATE":
			return typed.Format(time.DateOnly)
		case strings.HasPrefix(typeName, "TIME") && !strings.HasPrefix(typeName, "TIMESTAMP"):
			return typed.Format("15:04:05.999999")
		case strings.Contains(typeName, "TIME ZONE") || typeName == "TIMESTAMPTZ":
			return typed.UTC().Format("2006-01-02T15:04:05.999999Z")
		}
		return typed.Format("2006-01-02 15:04:05.999999")
	case duckdb.UUID:
		return core.NormalizeValue([16]byte(typed))
	case duckdb.Interval:
		return fmt.Sprintf("%d months %d days %s", typed.Months, typed.Days, time.Duration(typed.Micros)*time.Microsecond)
	case duckdb.Decimal:
		return typed.String()
	}
	return core.NormalizeValue(value)
}
