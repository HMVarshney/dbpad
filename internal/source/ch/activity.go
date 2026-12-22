package ch

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"dbpad/internal/core"
)

var _ core.ActivitySource = (*Source)(nil)

// Activity lists the connected user's own statements in system.processes of the node dbpad is connected to (not the
// other replicas), except this query itself, longest running first.
func (source *Source) Activity(ctx context.Context) ([]core.ActivityEntry, error) {
	statement := `select query_id, user, current_database, elapsed, left(query, {queryLimit:UInt32}),
			client_name, toString(address), toInt64(read_rows), toInt64(memory_usage)
		from system.processes
		where query_id != queryID() and user = currentUser()
		order by elapsed desc`
	rows, err := source.connection.Query(source.explorerContext(ctx, map[string]string{"queryLimit": fmt.Sprint(core.ActivityQueryLimit)}, explorerStatementSeconds), statement)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []core.ActivityEntry{}
	for rows.Next() {
		var entry core.ActivityEntry
		var elapsedSeconds float64
		if err := rows.Scan(&entry.ID, &entry.User, &entry.Database, &elapsedSeconds, &entry.Query,
			&entry.Application, &entry.ClientAddress, &entry.ReadRows, &entry.MemoryBytes); err != nil {
			return nil, err
		}
		entry.State = "running"
		entry.DurationMs = int64(elapsedSeconds * 1000)
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// CancelActivity kills one statement (KILL QUERY … ASYNC) over the shared connection; the query id is a bound
// parameter. A query that already finished matches nothing, which is not an error.
func (source *Source) CancelActivity(ctx context.Context, entryID string) error {
	if strings.TrimSpace(entryID) == "" {
		return fmt.Errorf("query id is required")
	}
	killCtx, cancelKill := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelKill()
	return source.connection.Exec(clickhouse.Context(killCtx, clickhouse.WithParameters(map[string]string{"query_id": entryID})),
		"KILL QUERY WHERE query_id = {query_id:String} ASYNC")
}
