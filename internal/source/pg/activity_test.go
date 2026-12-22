package pg

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func findActivity(entries []core.ActivityEntry, queryFragment string) (core.ActivityEntry, bool) {
	for _, entry := range entries {
		if strings.Contains(entry.Query, queryFragment) {
			return entry, true
		}
	}
	return core.ActivityEntry{}, false
}

func TestActivityListsAndCancelsARunningStatement(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()

	sleeper := adminConnection(t, explorerFixtureDatabase)
	sleeperDone := make(chan error, 1)
	go func() {
		_, err := sleeper.Exec(ctx, "select pg_sleep(60) /* activity-sleeper */")
		sleeperDone <- err
	}()
	// another role's running statement must not be listed (the panel is for the connected user's own queries)
	execScript(t, adminConnection(t, "postgres"), "drop role if exists dbpad_other_role; create role dbpad_other_role login")
	t.Cleanup(func() { execScript(t, adminConnection(t, "postgres"), "drop role if exists dbpad_other_role") })
	otherRoleConnection, otherErr := pgx.Connect(ctx, fmt.Sprintf("postgres://dbpad_other_role@127.0.0.1:%d/%s?sslmode=disable",
		coretest.TestPort(t, "DBPAD_TEST_PG_PORT"), explorerFixtureDatabase))
	if otherErr != nil {
		t.Fatal(otherErr)
	}
	otherRoleCtx, stopOtherRole := context.WithCancel(ctx)
	otherRoleDone := make(chan struct{})
	go func() {
		defer close(otherRoleDone)
		_, _ = otherRoleConnection.Exec(otherRoleCtx, "select pg_sleep(60) /* activity-other-role */")
	}()
	t.Cleanup(func() {
		stopOtherRole()
		<-otherRoleDone // a connection must not be closed while a statement uses it
		_ = otherRoleConnection.Close(context.Background())
	})
	idleInTransaction := adminConnection(t, explorerFixtureDatabase)
	execScript(t, idleInTransaction, "begin; select 1 /* activity-idle-tx */")

	var sleeperEntry core.ActivityEntry
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := source.Activity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if found, ok := findActivity(entries, "activity-sleeper"); ok {
			sleeperEntry = found
			if idleEntry, idleFound := findActivity(entries, "activity-idle-tx"); !idleFound || idleEntry.State != "idle in transaction" {
				t.Fatalf("idle transaction missing or wrong state: %+v", idleEntry)
			}
			if _, leaked := findActivity(entries, "activity-other-role"); leaked {
				t.Fatalf("another role's statement is listed: %+v", entries)
			}
			for _, entry := range entries {
				if strings.Contains(entry.Query, "pg_stat_activity") {
					t.Fatalf("the explorer's own statement is listed: %+v", entry)
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("running statement never listed: %+v", entries)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if sleeperEntry.State != "active" || sleeperEntry.Database != explorerFixtureDatabase || sleeperEntry.User != "dbpad" {
		t.Errorf("entry: %+v", sleeperEntry)
	}
	if _, err := strconv.Atoi(sleeperEntry.ID); err != nil {
		t.Errorf("id should be a pid: %q", sleeperEntry.ID)
	}

	if err := source.CancelActivity(ctx, sleeperEntry.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-sleeperDone:
		if err == nil || !strings.Contains(err.Error(), "canceling statement") {
			t.Fatalf("want a cancel error, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the statement was not cancelled")
	}
	// the session stays usable: cancel is not terminate
	if _, err := sleeper.Exec(ctx, "select 1"); err != nil {
		t.Errorf("session was closed by cancel: %v", err)
	}
	// a pid that is gone is not an error; a malformed id is
	if err := source.CancelActivity(ctx, "2147483000"); err != nil {
		t.Errorf("gone pid: %v", err)
	}
	for _, badID := range []string{"", "abc", "-5", "1; drop table x"} {
		if err := source.CancelActivity(ctx, badID); err == nil {
			t.Errorf("id %q should be rejected", badID)
		}
	}
}
