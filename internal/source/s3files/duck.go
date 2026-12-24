package s3files

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
		for _, lock := range []string{"SET allowed_directories = ['s3://']", "SET allowed_paths = [" + certificateFiles() + "]", "SET enable_external_access = false"} {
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

// replace turns a table name DuckDB does not know into a read of the Parquet files it stands for.
func (engine *duckEngine) replace(tableName string) (string, []any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	found, err := engine.source.files(ctx, tableName)
	if err != nil {
		return "", nil, err
	}
	urls := make([]string, len(found.files))
	for index, file := range found.files {
		urls[index] = "s3://" + found.bucket + "/" + file.Key
	}
	return "read_parquet", []any{urls}, nil
}

// located rewrites file-like table names into reads of their S3 addresses: DuckDB would look for them on the local disk.
func (engine *duckEngine) located(ctx context.Context, statement string) string {
	tables := sqlengine.QuotedTables(statement)
	for index := len(tables) - 1; index >= 0; index-- {
		table := tables[index]
		if !strings.ContainsAny(table.Name, "/.*?") {
			continue
		}
		found, err := engine.source.files(ctx, table.Name)
		if err != nil {
			continue // not a path of this bucket: DuckDB gets the statement as written
		}
		urls := make([]string, len(found.files))
		for position, file := range found.files {
			urls[position] = quoteLiteral("s3://" + found.bucket + "/" + file.Key)
		}
		statement = statement[:table.Start] + "read_parquet([" + strings.Join(urls, ", ") + "])" + statement[table.End:]
	}
	return statement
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
	rows, err := database.QueryContext(ctx, engine.located(ctx, "DESCRIBE SELECT * FROM "+quoteName(path)))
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
	return columns, rows.Err()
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
	statement = engine.located(ctx, statement)
	if wrapKeywords[keyword] {
		// DuckDB's driver builds the whole result before handing rows over, so the row cap has to be in the statement
		if parts := sqlsplit.Split(statement, sqlsplit.Postgres); len(parts) == 1 {
			statement = parts[0].Text // without the ";" and whatever comment follows it
		}
		statement = fmt.Sprintf("SELECT * FROM (\n%s\n) LIMIT %d", statement, rowCap+1)
	}
	rows, err := database.QueryContext(ctx, statement)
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
			return summary, err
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
		return summary, err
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
