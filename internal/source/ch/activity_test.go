package ch

import (
	"context"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func TestActivityListsAndCancelsARunningQuery(t *testing.T) {
	source := explorerFixture(t)
	ctx := context.Background()

	openedSession, err := source.OpenSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer openedSession.Close()
	queryDone := make(chan error, 1)
	go func() {
		_, queryErr := openedSession.Query(ctx, core.QueryRequest{
			QueryID: coretest.NextQueryID(t), RowCap: 10,
			SQL: "select sleepEachRow(0.5) /* activity-sleeper */ from numbers(60) settings max_block_size = 1",
		}, &coretest.CollectingSink{})
		queryDone <- queryErr
	}()

	var sleeperEntry core.ActivityEntry
	deadline := time.Now().Add(8 * time.Second)
	for {
		entries, activityErr := source.Activity(ctx)
		if activityErr != nil {
			t.Fatal(activityErr)
		}
		found := false
		for _, entry := range entries {
			if strings.Contains(entry.Query, "activity-sleeper") {
				sleeperEntry, found = entry, true
			}
			if strings.Contains(entry.Query, "system.processes") {
				t.Fatalf("the activity query lists itself: %+v", entry)
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("running query never listed: %+v", entries)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if sleeperEntry.State != "running" || sleeperEntry.ID == "" || sleeperEntry.User != "default" {
		t.Errorf("entry: %+v", sleeperEntry)
	}

	if err := source.CancelActivity(ctx, sleeperEntry.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case queryErr := <-queryDone:
		if queryErr == nil {
			t.Fatal("the query should have been killed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the query was not cancelled")
	}
	if err := source.CancelActivity(ctx, "no-such-query-id"); err != nil {
		t.Errorf("unknown query id: %v", err)
	}
	if err := source.CancelActivity(ctx, " "); err == nil {
		t.Error("blank id should be rejected")
	}
}
