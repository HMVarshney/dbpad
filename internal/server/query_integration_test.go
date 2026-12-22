package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/source/pg"
)

func runQueryLines(t *testing.T, handler http.Handler, sessionID string, profileID string, sql string) (int, []map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"sessionId": sessionID, "queryId": coretest.NextQueryID(t), "profileId": profileID, "sql": sql})
	response := send(handler, "POST", "/api/query", string(body), nil)
	var lines []map[string]any
	for _, rawLine := range strings.Split(strings.TrimSpace(response.Body.String()), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(rawLine), &line); err != nil {
			t.Fatalf("bad NDJSON line %q: %v", rawLine, err)
		}
		lines = append(lines, line)
	}
	return response.Code, lines
}

func TestQueryStreamsAgainstPostgres(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	writable := core.Profile{ID: "rw", Name: "rw", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	readOnly := writable
	readOnly.ID, readOnly.Name, readOnly.ReadOnly = "ro", "ro", true
	profiles := []core.Profile{writable, readOnly}
	manager := core.NewManager(map[core.Kind]core.Opener{core.KindPostgres: pg.Open}, coretest.NoSecrets{},
		func(profileID string) (core.Profile, bool) {
			for _, profile := range profiles {
				if profile.ID == profileID {
					return profile, true
				}
			}
			return core.Profile{}, false
		})
	t.Cleanup(manager.CloseAll)
	handler := newTestHandler(t, manager, profiles, fakePasswords{map[string]string{}})

	status, lines := runQueryLines(t, handler, "tab-1", "rw", "select 1 as one, 'a' as letter")
	if status != http.StatusOK || len(lines) != 3 {
		t.Fatalf("status %d lines %v", status, lines)
	}
	if lines[0]["type"] != "columns" || lines[1]["type"] != "rows" || lines[2]["type"] != "done" {
		t.Fatalf("line types: %v", lines)
	}
	summary := lines[2]["summary"].(map[string]any)
	if summary["rowsReturned"].(float64) != 1 || summary["hasResultSet"] != true {
		t.Errorf("summary %v", summary)
	}

	_, lines = runQueryLines(t, handler, "tab-2", "ro", "set default_transaction_read_only = off")
	last := lines[len(lines)-1]
	if last["type"] != "error" || last["readOnlyBlocked"] != true || last["cancelled"] != false {
		t.Errorf("expected readOnlyBlocked error, got %v", last)
	}

	history := send(handler, "GET", "/api/history?profileId=ro", "", nil)
	if !strings.Contains(history.Body.String(), "default_transaction_read_only") {
		t.Errorf("history: %s", history.Body.String())
	}
}
