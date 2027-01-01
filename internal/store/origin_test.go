package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestHistoryFromBeforeOriginIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dbpad.db")
	oldDatabase, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)") // as every dbpad made it
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldDatabase.Exec(schema + `insert into history (profile_id, database_name, statement, started_at, duration_ms, rows_returned, rows_affected)
		values ('example', 'main', 'select 1', 1, 1, 1, 0);`); err != nil {
		t.Fatal(err)
	}
	_ = oldDatabase.Close()

	// the app and dbpad-mcp may start together
	var openers sync.WaitGroup
	openErrors := make(chan error, 4)
	for range 4 {
		openers.Add(1)
		go func() {
			defer openers.Done()
			openedStore, err := Open(path)
			if err == nil {
				err = openedStore.Close()
			}
			openErrors <- err
		}()
	}
	openers.Wait()
	close(openErrors)
	for err := range openErrors {
		if err != nil {
			t.Errorf("open: %v", err)
		}
	}

	upgradedStore, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgradedStore.Close()
	if _, err := upgradedStore.AddHistory(context.Background(), HistoryEntry{ProfileID: "example", Statement: "select 2", StartedAt: time.Now(), Origin: OriginAI}); err != nil {
		t.Fatal(err)
	}
	entries, err := upgradedStore.SearchHistory(context.Background(), "example", "", 10)
	if err != nil || len(entries) != 2 || entries[0].Origin != OriginAI || entries[1].Origin != "" {
		t.Fatalf("entries %+v, %v", entries, err)
	}
}
