package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryRoundTripAndSearch(t *testing.T) {
	localStore, err := Open(filepath.Join(t.TempDir(), "dbpad.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer localStore.Close()
	ctx := context.Background()
	baseTime := time.Now().Add(-time.Hour)
	for offset, statement := range []string{"select 1", "SELECT * FROM brands", "insert into t values (1)"} {
		if _, err := localStore.AddHistory(ctx, HistoryEntry{ProfileID: "pg-a", Database: "app", Statement: statement,
			StartedAt: baseTime.Add(time.Duration(offset) * time.Minute), DurationMs: 3, RowsReturned: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := localStore.AddHistory(ctx, HistoryEntry{ProfileID: "ch-b", Statement: "select brands", StartedAt: baseTime}); err != nil {
		t.Fatal(err)
	}

	allEntries, err := localStore.SearchHistory(ctx, "", "", 0)
	if err != nil || len(allEntries) != 4 || allEntries[0].Statement != "insert into t values (1)" {
		t.Fatalf("all: %+v err %v", allEntries, err)
	}
	matchingEntries, err := localStore.SearchHistory(ctx, "pg-a", "brands", 0)
	if err != nil || len(matchingEntries) != 1 || matchingEntries[0].Statement != "SELECT * FROM brands" {
		t.Fatalf("search: %+v err %v", matchingEntries, err)
	}
}
