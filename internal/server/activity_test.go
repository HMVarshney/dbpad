package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/source/pg"
)

func TestActivityRoutesRejectSourcesWithoutActivity(t *testing.T) {
	provider := &fakeSchemaProvider{source: &fakeSchemaSource{}}
	handler := newSchemaTestHandler(t, &fakeRunner{}, provider, []core.Profile{{ID: "p1", Name: "p1", Kind: core.KindRedis}})
	if response := send(handler, "GET", "/api/profiles/p1/activity", "", nil); response.Code != http.StatusUnprocessableEntity {
		t.Errorf("list: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "POST", "/api/profiles/p1/activity/cancel", `{"id":"1"}`, nil); response.Code != http.StatusUnprocessableEntity {
		t.Errorf("cancel: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "POST", "/api/profiles/p1/activity/cancel", `{}`, nil); response.Code != http.StatusBadRequest {
		t.Errorf("cancel without id: %d", response.Code)
	}
}

func TestActivityRoutesAgainstPostgres(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	// a read-only prod profile: cancelling a statement is allowed there (it changes no data)
	profile := core.Profile{ID: "pg", Name: "pg", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres",
		User: "dbpad", Prod: true, ReadOnly: true}
	manager := core.NewManager(map[core.Kind]core.Opener{core.KindPostgres: pg.Open}, coretest.NoSecrets{},
		func(profileID string) (core.Profile, bool) { return profile, profileID == profile.ID })
	t.Cleanup(manager.CloseAll)
	handler := newSchemaTestHandler(t, manager, manager, []core.Profile{profile})

	database, err := pgx.Connect(context.Background(), fmt.Sprintf("postgres://dbpad@127.0.0.1:%d/postgres?sslmode=disable", port))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close(context.Background())
	sleeperDone := make(chan error, 1)
	go func() {
		_, execErr := database.Exec(context.Background(), "select pg_sleep(60) /* route-sleeper */")
		sleeperDone <- execErr
	}()

	var sleeperID string
	deadline := time.Now().Add(5 * time.Second)
	for sleeperID == "" {
		response := send(handler, "GET", "/api/profiles/pg/activity", "", nil)
		if response.Code != http.StatusOK {
			t.Fatalf("list: %d %s", response.Code, response.Body.String())
		}
		var listed struct {
			Entries []core.ActivityEntry `json:"entries"`
		}
		decodeRecorder(t, response, &listed)
		for _, entry := range listed.Entries {
			if strings.Contains(entry.Query, "route-sleeper") {
				sleeperID = entry.ID
			}
		}
		if sleeperID == "" && time.Now().After(deadline) {
			t.Fatalf("statement never listed: %+v", listed.Entries)
		}
		time.Sleep(50 * time.Millisecond)
	}

	body, _ := json.Marshal(map[string]string{"id": sleeperID})
	if response := send(handler, "POST", "/api/profiles/pg/activity/cancel", string(body), nil); response.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", response.Code, response.Body.String())
	}
	select {
	case execErr := <-sleeperDone:
		if execErr == nil || !strings.Contains(execErr.Error(), "canceling statement") {
			t.Fatalf("want cancel error, got %v", execErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("statement was not cancelled")
	}
}
