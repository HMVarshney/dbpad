// Package ch is the ClickHouse module. Only ClickHouse 25.8 is supported.
package ch

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"dbpad/internal/core"
	"dbpad/internal/sqlsplit"
)

// SupportedVersionPrefix is the only ClickHouse version dbpad targets.
const SupportedVersionPrefix = "25.8."

// Source is one profile and database. It keeps a small shared connection
// for control statements (KILL QUERY); statements run in sessions, one
// dedicated connection per editor tab.
type Source struct {
	options       clickhouse.Options
	connection    driver.Conn
	serverVersion string
	readOnly      bool
}

var _ core.SQLSource = (*Source)(nil)

// Open is the core.Opener for ClickHouse.
func Open(ctx context.Context, profile core.Profile, password string, databaseOverride string) (core.Source, error) {
	database := profile.Database
	if databaseOverride != "" {
		database = databaseOverride
	}
	// HTTP is the default: tab sessions use a server-side session_id that
	// survives query errors. Over native, the driver drops the connection on
	// any error, which resets the tab's session.
	protocol := clickhouse.HTTP
	if profile.Protocol == "native" {
		protocol = clickhouse.Native
	}
	port := profile.Port
	if port == 0 {
		port = defaultPort(protocol, profile.TLS)
	}
	options := &clickhouse.Options{
		Protocol: protocol,
		Addr:     []string{net.JoinHostPort(profile.Host, strconv.Itoa(port))},
		Auth: clickhouse.Auth{
			Database: database,
			Username: profile.User,
			Password: password,
		},
		DialTimeout:     10 * time.Second,
		MaxOpenConns:    4,
		MaxIdleConns:    2,
		ConnMaxLifetime: 10 * time.Minute,
		ClientInfo: clickhouse.ClientInfo{
			Products: []struct{ Name, Version string }{{Name: "dbpad", Version: "0.1"}},
		},
		Settings: clickhouse.Settings{},
	}
	if profile.TLS {
		options.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if profile.ReadOnly {
		// readonly=2 blocks writes and DDL but still lets queries change
		// settings, which the row cap needs (readonly=1 would forbid that).
		options.Settings["readonly"] = 2
	}
	connection, err := clickhouse.Open(options)
	if err != nil {
		return nil, err
	}
	if err := connection.Ping(ctx); err != nil {
		_ = connection.Close()
		return nil, explainStrictReadOnly(err)
	}
	serverVersion, err := connection.ServerVersion()
	if err != nil {
		_ = connection.Close()
		return nil, explainStrictReadOnly(err)
	}
	if profile.ReadOnly && options.Protocol == clickhouse.Native {
		// over native the ping sends no settings, so a user that may not change any would only fail later
		if err := connection.Exec(ctx, "select 1"); err != nil {
			_ = connection.Close()
			return nil, explainStrictReadOnly(err)
		}
	}
	return &Source{options: *options, connection: connection, serverVersion: serverVersion.String(), readOnly: profile.ReadOnly}, nil
}

// explainStrictReadOnly says what to do about a user whose own settings have readonly = 1: that forbids every setting,
// also the row cap and the time limit dbpad sends.
func explainStrictReadOnly(err error) error {
	if strings.Contains(err.Error(), "setting in readonly mode") {
		return fmt.Errorf("this ClickHouse user has readonly = 1, which forbids the limits dbpad sets; use a user with only SELECT grants, or readonly = 2: %w", err)
	}
	return err
}

// OpenSession opens a dedicated connection. Over the native protocol the
// TCP connection is the server session; over HTTP a session_id is used.
func (source *Source) OpenSession(ctx context.Context) (core.SQLSession, error) {
	sessionOptions := source.options
	sessionOptions.MaxOpenConns = 1
	sessionOptions.MaxIdleConns = 1
	sessionOptions.ConnMaxLifetime = 24 * time.Hour
	sessionOptions.Settings = clickhouse.Settings{}
	for name, value := range source.options.Settings {
		sessionOptions.Settings[name] = value
	}
	if sessionOptions.Protocol == clickhouse.HTTP {
		sessionOptions.Settings["session_id"] = "dbpad-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		sessionOptions.Settings["session_timeout"] = 3600
	}
	connection, err := clickhouse.Open(&sessionOptions)
	if err != nil {
		return nil, err
	}
	if err := connection.Ping(ctx); err != nil {
		_ = connection.Close()
		return nil, err
	}
	return &Session{source: source, connection: connection}, nil
}

func defaultPort(protocol clickhouse.Protocol, useTLS bool) int {
	switch {
	case protocol == clickhouse.HTTP && useTLS:
		return 8443
	case protocol == clickhouse.HTTP:
		return 8123
	case useTLS:
		return 9440
	default:
		return 9000
	}
}

// ServerVersion is the connected server's version string.
func (source *Source) ServerVersion() string { return source.serverVersion }

// VersionSupported reports whether the server is the supported 25.8 line.
func (source *Source) VersionSupported() bool {
	return strings.HasPrefix(source.serverVersion, SupportedVersionPrefix)
}

func (source *Source) Kind() core.Kind { return core.KindClickHouse }

func (source *Source) Capabilities() []core.Capability {
	return []core.Capability{core.CapabilitySQL, core.CapabilitySchema, core.CapabilityEdit, core.CapabilityExplain, core.CapabilityImport}
}

func (source *Source) Close() error { return source.connection.Close() }

// Session is one dedicated ClickHouse connection.
type Session struct {
	source         *Source
	connection     driver.Conn
	mutex          sync.Mutex
	runningQueryID string
	// lost is set when a statement was force-cancelled on the client: the
	// driver dropped the connection, so the server session is gone.
	lost bool
}

func (session *Session) Close() error { return session.connection.Close() }

// Cancel kills the running statement on the server, over the source's
// shared connection (the session's own connection is busy with it). The
// session connection stays open.
func (session *Session) Cancel(ctx context.Context) error {
	session.mutex.Lock()
	queryID := session.runningQueryID
	session.mutex.Unlock()
	if queryID == "" {
		return nil
	}
	killCtx, cancelKill := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelKill()
	return session.source.connection.Exec(clickhouse.Context(killCtx, clickhouse.WithParameters(map[string]string{"query_id": queryID})),
		"KILL QUERY WHERE query_id = {query_id:String} ASYNC")
}

// Query runs one statement. Statements that return rows are streamed; others
// are executed. The row cap is enforced on the server (max_result_rows with
// result_overflow_mode=break) and again on the client.
func (session *Session) Query(ctx context.Context, request core.QueryRequest, sink core.ResultSink) (summary core.QuerySummary, err error) {
	session.mutex.Lock()
	if session.lost {
		session.mutex.Unlock()
		return core.QuerySummary{}, core.ErrSessionLost
	}
	if session.source.readOnly && sqlsplit.ContainsKeyword(request.SQL, sqlsplit.ClickHouse, "READONLY") {
		session.mutex.Unlock()
		return core.QuerySummary{}, core.ErrReadOnlyOverride
	}
	if request.Guard != nil {
		if guardErr := checkGuarded(request); guardErr != nil {
			session.mutex.Unlock()
			return core.QuerySummary{}, guardErr
		}
		if request.Guard.Explain {
			request.SQL = "EXPLAIN indexes = 1 " + request.SQL
		}
	}
	session.runningQueryID = request.QueryID
	session.mutex.Unlock()
	defer func() {
		session.mutex.Lock()
		session.runningQueryID = ""
		// Over native the driver closes the connection on any error, so the
		// server session (SET values, temporary tables) is gone.
		if err != nil && (ctx.Err() != nil || session.source.options.Protocol == clickhouse.Native) {
			session.lost = true
			err = fmt.Errorf("%w (%v)", core.ErrSessionLost, err)
		}
		session.mutex.Unlock()
	}()
	queryOptions := []clickhouse.QueryOption{clickhouse.WithQueryID(request.QueryID)}
	if len(request.Params) > 0 {
		parameterValues, err := parameterStrings(request.SQL, request.Params)
		if err != nil {
			return core.QuerySummary{}, err
		}
		queryOptions = append(queryOptions, clickhouse.WithParameters(parameterValues))
	}

	if !returnsRows(request.SQL) {
		execCtx := clickhouse.Context(ctx, queryOptions...)
		return core.QuerySummary{}, session.connection.Exec(execCtx, request.SQL)
	}

	querySettings := clickhouse.Settings{
		"max_result_rows":      request.RowCap + 1,
		"result_overflow_mode": "break",
	}
	if request.Guard != nil {
		session.addGuardSettings(querySettings, request.Guard)
	}
	queryOptions = append(queryOptions, clickhouse.WithSettings(querySettings))
	rows, err := session.connection.Query(clickhouse.Context(ctx, queryOptions...), request.SQL)
	if err != nil {
		return core.QuerySummary{}, err
	}
	defer rows.Close()

	summary = core.QuerySummary{HasResultSet: true}
	columnTypes := rows.ColumnTypes()
	columns := make([]core.Column, len(columnTypes))
	scanTypes := make([]reflect.Type, len(columnTypes))
	converters := make([]func(any) any, len(columnTypes))
	for index, columnType := range columnTypes {
		columns[index] = core.Column{Name: columnType.Name(), Type: columnType.DatabaseTypeName()}
		scanTypes[index] = columnType.ScanType()
		converters[index] = converterFor(columnType.DatabaseTypeName())
	}
	if err := sink.Columns(columns); err != nil {
		return summary, err
	}

	rowBatch := make([][]any, 0, core.RowBatchSize)
	for rows.Next() {
		if summary.RowsReturned >= request.RowCap {
			// The server already stopped near the cap (result_overflow_mode
			// = break); drain the rest of its last block so the session
			// connection stays usable.
			summary.Truncated = true
			continue
		}
		scanTargets := make([]any, len(scanTypes))
		for index, scanType := range scanTypes {
			scanTargets[index] = reflect.New(scanType).Interface()
		}
		if err := rows.Scan(scanTargets...); err != nil {
			return summary, err
		}
		rowValues := make([]any, len(scanTargets))
		for index, scanTarget := range scanTargets {
			rowValues[index] = converters[index](reflect.ValueOf(scanTarget).Elem().Interface())
		}
		rowBatch = append(rowBatch, rowValues)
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

// parameterStrings checks every {name:Type} placeholder has a value and
// formats the values for server-side binding.
func parameterStrings(statement string, values map[string]any) (map[string]string, error) {
	parameterValues := map[string]string{}
	for _, parameter := range sqlsplit.Parameters(statement, sqlsplit.ClickHouse) {
		value, provided := values[parameter.Name]
		if !provided {
			return nil, fmt.Errorf("no value for parameter {%s:%s}", parameter.Name, parameter.Type)
		}
		parameterValues[parameter.Name] = fmt.Sprint(value)
	}
	return parameterValues, nil
}

// rowReturningKeywords start statements that produce a result set.
var rowReturningKeywords = map[string]bool{
	"SELECT": true, "WITH": true, "SHOW": true, "DESCRIBE": true, "DESC": true,
	"EXPLAIN": true, "EXISTS": true, "CHECK": true, "VALUES": true, "FROM": true,
}

// returnsRows reports whether a statement produces a result set, judged by
// its first keyword (after comments and opening parentheses).
func returnsRows(statement string) bool {
	return rowReturningKeywords[strings.ToUpper(sqlsplit.FirstKeyword(statement, sqlsplit.ClickHouse))]
}

// converterFor returns the value converter for a ClickHouse column type.
// Date and Date32 render as calendar dates (the driver returns midnight
// timestamps); everything else is normalized with []uint8 read as numbers.
func converterFor(databaseTypeName string) func(any) any {
	baseType := strings.TrimSuffix(strings.TrimPrefix(databaseTypeName, "Nullable("), ")")
	if baseType == "Date" || baseType == "Date32" {
		return func(value any) any {
			reflected := reflect.ValueOf(value)
			for reflected.Kind() == reflect.Pointer {
				if reflected.IsNil() {
					return nil
				}
				reflected = reflected.Elem()
			}
			if day, isTime := reflected.Interface().(time.Time); isTime {
				return day.Format(time.DateOnly)
			}
			return core.NormalizeValueBytesAsNumbers(value)
		}
	}
	return core.NormalizeValueBytesAsNumbers
}
