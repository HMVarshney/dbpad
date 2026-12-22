package pg

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
)

var _ core.ActivitySource = (*Source)(nil)

// Activity lists the connected role's own client backends that run a statement or sit idle inside a transaction
// (they hold locks), except the explorer's own connection. Other roles' sessions are never listed or cancellable here.
func (source *Source) Activity(ctx context.Context) ([]core.ActivityEntry, error) {
	entries := []core.ActivityEntry{}
	err := source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		rows, err := connection.Query(ctx, `select activity.pid, coalesce(activity.usename, ''), coalesce(activity.datname, ''),
				coalesce(activity.state, ''),
				(extract(epoch from now() - coalesce(case when activity.state = 'active' then activity.query_start end, activity.xact_start, activity.query_start)) * 1000)::bigint,
				left(coalesce(activity.query, ''), $1::int),
				coalesce(activity.wait_event_type || ':' || activity.wait_event, ''),
				pg_blocking_pids(activity.pid),
				coalesce(activity.application_name, ''), coalesce(host(activity.client_addr), '')
			from pg_stat_activity activity
			where activity.backend_type = 'client backend'
				and activity.pid <> pg_backend_pid()
				and activity.usename = current_user
				and (activity.state = 'active' or activity.state like 'idle in transaction%')
			order by 5 desc nulls last, activity.pid`, core.ActivityQueryLimit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entry core.ActivityEntry
			var processID int32
			var durationMs *int64
			var blockingProcessIDs []int32
			if err := rows.Scan(&processID, &entry.User, &entry.Database, &entry.State, &durationMs, &entry.Query,
				&entry.Wait, &blockingProcessIDs, &entry.Application, &entry.ClientAddress); err != nil {
				return err
			}
			entry.ID = strconv.Itoa(int(processID))
			if durationMs != nil {
				entry.DurationMs = *durationMs
			}
			for _, blockingProcessID := range blockingProcessIDs {
				entry.BlockedBy = append(entry.BlockedBy, int(blockingProcessID))
			}
			entries = append(entries, entry)
		}
		return rows.Err()
	})
	return entries, err
}

// CancelActivity sends a cancel request (pg_cancel_backend) to one backend: it stops the running statement and
// leaves the session open. The pid is bound as a parameter. A backend that is gone is not an error.
func (source *Source) CancelActivity(ctx context.Context, entryID string) error {
	processID, parseErr := strconv.ParseInt(entryID, 10, 32)
	if parseErr != nil || processID <= 0 {
		return fmt.Errorf("invalid backend pid %q", entryID)
	}
	return source.withExplorerConnection(ctx, explorerStatementTimeout, func(ctx context.Context, connection *pgx.Conn) error {
		var signalled bool
		if err := connection.QueryRow(ctx, `select pg_cancel_backend($1::int)`, int32(processID)).Scan(&signalled); err != nil {
			return err // "must be a member of the role whose process is being canceled" and similar come back as is
		}
		return nil
	})
}
