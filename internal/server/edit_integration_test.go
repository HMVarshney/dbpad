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

func TestEditEndpointsAgainstPostgres(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	writable := core.Profile{ID: "rw", Name: "rw", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	readOnly := writable
	readOnly.ID, readOnly.Name, readOnly.ReadOnly = "ro", "ro", true
	clickhouse := core.Profile{ID: "ch", Name: "ch", Kind: core.KindClickHouse}
	profiles := []core.Profile{writable, readOnly, clickhouse}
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

	runQueryLines(t, handler, "edit-tab", "rw", "drop table if exists dbpad_http_edit")
	runQueryLines(t, handler, "edit-tab", "rw", "create table dbpad_http_edit (id int primary key, label text)")
	runQueryLines(t, handler, "edit-tab", "rw", "insert into dbpad_http_edit values (1, 'one'), (2, 'two')")
	_, lines := runQueryLines(t, handler, "edit-tab", "rw", "select id, label from dbpad_http_edit order by id")
	columns := lines[0]["columns"]

	post := func(path string, profileID string, extra map[string]any) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"sessionId": "edit-tab", "profileId": profileID, "columns": columns}
		for key, value := range extra {
			body[key] = value
		}
		encoded, _ := json.Marshal(body)
		response := send(handler, "POST", path, string(encoded), nil)
		var decoded map[string]any
		decodeRecorder(t, response, &decoded)
		return response.Code, decoded
	}

	status, target := post("/api/edit/describe", "rw", nil)
	if status != http.StatusOK || target["editable"] != true || target["table"] != "dbpad_http_edit" {
		t.Fatalf("describe: %d %v", status, target)
	}
	changes := []map[string]any{
		{"kind": "update", "key": map[string]any{"id": 1}, "values": map[string]any{"label": "uno"}},
		{"kind": "delete", "key": map[string]any{"id": 2}},
	}
	status, preview := post("/api/edit/preview", "rw", map[string]any{"target": target, "changes": changes})
	statements, _ := preview["statements"].([]any)
	if status != http.StatusOK || len(statements) != 2 || !strings.HasPrefix(statements[0].(string), `UPDATE "public"."dbpad_http_edit"`) {
		t.Fatalf("preview: %d %v", status, preview)
	}
	status, failure := post("/api/edit/apply", "rw", map[string]any{"target": target, "changes": []map[string]any{
		changes[0], {"kind": "delete", "key": map[string]any{"id": 77}}}})
	if status != http.StatusUnprocessableEntity || !strings.Contains(failure["message"].(string), "change 2") {
		t.Fatalf("failed apply: %d %v", status, failure)
	}
	status, bad := post("/api/edit/apply", "rw", map[string]any{"target": target, "changes": []map[string]any{{"kind": "update", "key": map[string]any{"id": 1}, "values": map[string]any{"nope": "x"}}}})
	if status != http.StatusBadRequest {
		t.Fatalf("invalid apply: %d %v", status, bad)
	}
	status, wrongTable := post("/api/edit/apply", "rw", map[string]any{"target": map[string]any{"tableOid": 1}, "changes": changes})
	if status != http.StatusConflict {
		t.Fatalf("table changed: %d %v", status, wrongTable)
	}
	status, result := post("/api/edit/apply", "rw", map[string]any{"target": target, "changes": changes})
	if status != http.StatusOK || result["applied"].(float64) != 2 || result["inUserTransaction"] != false {
		t.Fatalf("apply: %d %v", status, result)
	}
	_, lines = runQueryLines(t, handler, "edit-tab", "rw", "select id, label from dbpad_http_edit")
	if rows := lines[1]["rows"].([]any); len(rows) != 1 || rows[0].([]any)[1] != "uno" {
		t.Errorf("table after apply: %v", lines[1])
	}
	history := send(handler, "GET", "/api/history?profileId=rw", "", nil)
	if !strings.Contains(history.Body.String(), "UPDATE") || !strings.Contains(history.Body.String(), `;\nDELETE FROM`) {
		t.Errorf("history: %s", history.Body.String())
	}

	status, readOnlyTarget := post("/api/edit/describe", "ro", nil)
	if status != http.StatusOK || readOnlyTarget["editable"] != false || readOnlyTarget["reason"] != "read-only profile" {
		t.Errorf("read-only describe: %d %v", status, readOnlyTarget)
	}
	if status, _ = post("/api/edit/apply", "ro", map[string]any{"target": target, "changes": changes}); status != http.StatusForbidden {
		t.Errorf("read-only apply: %d", status)
	}
	if status, _ = post("/api/edit/preview", "ro", map[string]any{"target": target, "changes": changes}); status != http.StatusForbidden {
		t.Errorf("read-only preview: %d", status)
	}
	status, clickhouseTarget := post("/api/edit/describe", "ch", nil)
	if status != http.StatusOK || clickhouseTarget["editable"] != false || !strings.Contains(clickhouseTarget["reason"].(string), "Postgres only") {
		t.Errorf("clickhouse describe: %d %v", status, clickhouseTarget)
	}
}
