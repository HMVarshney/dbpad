package aitools

import (
	"cmp"
	"context"
	"fmt"
	"strconv"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

// maxKeysPerPage keeps a page of keys within one answer.
const maxKeysPerPage = 500

// There is no tool for Redis commands: some that only read show the server's password (CONFIG GET) or hold up the
// server on a large key (HGETALL).

func (service *Service) redisDatabases(ctx context.Context, profile core.Profile) (DatabaseList, error) {
	source, err := service.manager.KeyValueSource(ctx, profile.ID, "")
	if err != nil {
		return DatabaseList{}, err
	}
	found, err := source.Databases(ctx)
	if err != nil {
		return DatabaseList{}, err
	}
	list := DatabaseList{Databases: []string{}, KeyCounts: map[string]int64{}}
	for _, database := range found.Databases {
		name := strconv.Itoa(database.Index)
		list.Databases = append(list.Databases, name)
		list.KeyCounts[name] = database.Keys
	}
	return list, nil
}

// KeysInput is one page of keys.
type KeysInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Database   string `json:"database,omitempty" jsonschema:"database number; empty = the connection's default"`
	Match      string `json:"match,omitempty" jsonschema:"glob pattern such as user:*; empty = every key"`
	Cursor     string `json:"cursor,omitempty" jsonschema:"next from the previous answer"`
}

// Keys finds keys with SCAN.
func (service *Service) Keys(ctx context.Context, input KeysInput) (QueryResult, error) {
	entry := store.HistoryEntry{ProfileID: input.Connection, Database: input.Database,
		Statement: fmt.Sprintf("SCAN %s%s COUNT %d", cmp.Or(input.Cursor, "0"), matchArgument(input.Match), maxKeysPerPage)}
	var result QueryResult
	err := service.withRedis(ctx, &entry, func(source core.KeyValueSource) error {
		page, err := source.ScanKeys(ctx, core.KeyScanRequest{Match: input.Match, Cursor: input.Cursor, Count: maxKeysPerPage})
		if err != nil {
			return err
		}
		rows := make([][]any, len(page.Keys))
		for index, key := range page.Keys {
			rows[index] = []any{key.Key, key.Type, key.TTLMs}
		}
		next := page.Cursor
		if page.Done {
			next = ""
		}
		columns := []core.Column{{Name: "key", Type: "string"}, {Name: "type", Type: "string"}, {Name: "ttlMs (-1 = never expires)", Type: "number"}}
		result, err = service.page(columns, rows, next, "use a narrower match")
		if len(rows) == 0 && next != "" {
			result.Incomplete = "no such key so far, but the search is not finished: continue with next"
		}
		return err
	}, &result)
	return result, err
}

// KeyInput is one page of a key's value.
type KeyInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Database   string `json:"database,omitempty" jsonschema:"database number; empty = the connection's default"`
	Key        string `json:"key" jsonschema:"the key's exact name"`
	Match      string `json:"match,omitempty" jsonschema:"glob pattern for the fields of a hash or the members of a set; ignored for other types"`
	Cursor     string `json:"cursor,omitempty" jsonschema:"next from the previous answer"`
	MaxRows    int    `json:"maxRows,omitempty" jsonschema:"about how many fields, members or entries to return, 1 to 1000; default 100"`
}

// KeyValue is the answer to ReadKey.
type KeyValue struct {
	QueryResult
	Type string `json:"type"`
	// Length is the whole value's: bytes of a string, entries of anything else.
	Length int64 `json:"length"`
	TTLMs  int64 `json:"ttlMs"`
}

// ReadKey returns one page of a key's value. Streams come newest first.
func (service *Service) ReadKey(ctx context.Context, input KeyInput) (KeyValue, error) {
	rowCount := min(cmp.Or(max(input.MaxRows, 0), defaultRows), maxRows)
	entry := store.HistoryEntry{ProfileID: input.Connection, Database: input.Database, Statement: "TYPE " + strconv.Quote(input.Key)}
	var value KeyValue
	err := service.withRedis(ctx, &entry, func(source core.KeyValueSource) error {
		detail, err := source.KeyDetail(ctx, input.Key)
		if err != nil {
			return err
		}
		entry.Statement = readStatement(detail.Type, input, rowCount)
		page, err := source.ValuePage(ctx, core.ValuePageRequest{Key: input.Key, Cursor: input.Cursor, Count: rowCount, Match: input.Match})
		if err != nil {
			return err
		}
		if len(page.Columns) == 0 {
			return fmt.Errorf("dbpad cannot read keys of type %s", page.Type)
		}
		result, err := service.page(page.Columns, page.Rows, page.Next, "use a smaller maxRows, or match")
		if page.Truncated {
			result.Incomplete = "this is only the start of the value"
		}
		value = KeyValue{QueryResult: result, Type: page.Type, Length: detail.Length, TTLMs: detail.TTLMs}
		return err
	}, &value.QueryResult)
	return value, err
}

// withRedis runs read on a Redis connection, records it, and completes result with where and how long it ran.
func (service *Service) withRedis(ctx context.Context, entry *store.HistoryEntry, read func(core.KeyValueSource) error, result *QueryResult) error {
	connectionName := ""
	err := service.recorded(ctx, entry, func() error {
		profile, release, err := service.use(ctx, entry.ProfileID, core.KindRedis)
		if err != nil {
			return err
		}
		defer release()
		connectionName = profile.Name
		entry.ProfileID, entry.Database = profile.ID, cmp.Or(entry.Database, profile.Database, "0")
		source, err := service.manager.KeyValueSource(ctx, profile.ID, entry.Database)
		if err != nil {
			return err
		}
		if err := read(source); err != nil {
			return err
		}
		entry.RowsReturned = len(result.Rows)
		return nil
	})
	result.Connection, result.Database, result.DurationMs = connectionName, entry.Database, entry.DurationMs
	return err
}

// readStatement is the command ValuePage sends for a type, for the history.
func readStatement(keyType string, input KeyInput, rowCount int) string {
	key, cursor := strconv.Quote(input.Key), cmp.Or(input.Cursor, "0")
	offset, _ := strconv.Atoi(cursor)
	switch keyType {
	case "string":
		return "GET " + key
	case "hash":
		return fmt.Sprintf("HSCAN %s %s%s COUNT %d", key, cursor, matchArgument(input.Match), rowCount)
	case "set":
		return fmt.Sprintf("SSCAN %s %s%s COUNT %d", key, cursor, matchArgument(input.Match), rowCount)
	case "list":
		return fmt.Sprintf("LRANGE %s %d %d", key, offset, offset+rowCount-1)
	case "zset":
		return fmt.Sprintf("ZRANGE %s %d %d WITHSCORES", key, offset, offset+rowCount-1)
	case "stream":
		rangeEnd := "+"
		if input.Cursor != "" {
			rangeEnd = "(" + input.Cursor
		}
		return fmt.Sprintf("XREVRANGE %s %s - COUNT %d", key, rangeEnd, rowCount)
	}
	return "TYPE " + key
}

func matchArgument(pattern string) string {
	if pattern == "" {
		return ""
	}
	return " MATCH " + strconv.Quote(pattern)
}
