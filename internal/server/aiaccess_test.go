package server

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/profiles"
	"dbpad/internal/settings"
)

func TestAIAccessRoutes(t *testing.T) {
	directory := t.TempDir()
	sharedPath := filepath.Join(directory, "shared.yaml")
	writeSharedFile(t, sharedPath)
	registry, err := profiles.NewRegistry(sharedPath, filepath.Join(directory, "personal.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	passwords := fakePasswords{map[string]string{}}
	settingsStore := settings.NewStore(filepath.Join(directory, "settings.yaml"))
	handler := New(Config{Runner: closeRecordingRunner{closedProfileIDs: &[]string{}}, ListProfiles: registry.List, ProfileByID: registry.ByID,
		Registry: registry, Passwords: passwords, Settings: settingsStore, AICommand: "/example/dbpad-mcp", AIArguments: []string{"-shared-profiles", "/example/team.yaml"}})
	expectStatus := func(method string, path string, body string, wantedStatus int) {
		t.Helper()
		if recorder := send(handler, method, path, body, nil); recorder.Code != wantedStatus {
			t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, recorder.Code, recorder.Body, wantedStatus)
		}
	}
	create := func(body string) profileResponse {
		t.Helper()
		var created profileResponse
		recorder := send(handler, "POST", "/api/profiles", body, nil)
		if recorder.Code != http.StatusCreated {
			t.Fatalf("create: %d %s", recorder.Code, recorder.Body)
		}
		decodeRecorder(t, recorder, &created)
		return created
	}

	if setup := send(handler, "GET", "/api/ai-access", "", nil).Body.String(); !strings.Contains(setup, `{"command":"/example/dbpad-mcp","arguments":["-shared-profiles","/example/team.yaml"]}`) {
		t.Fatalf("setup: %s", setup)
	}

	production := create(`{"name":"Prod","kind":"postgres","host":"db.example","user":"owner","prod":true}`)
	if production.AIAccess {
		t.Fatal("AI access is on for a new connection")
	}
	productionPath := "/api/profiles/" + production.ID
	expectStatus("PUT", productionPath+"/ai-access", `{"enabled":true}`, http.StatusBadRequest)
	expectStatus("PUT", productionPath, `{"name":"Prod","kind":"postgres","host":"db.example","user":"owner","prod":true,"readOnlyUser":"reader"}`, http.StatusOK)
	expectStatus("PUT", productionPath+"/read-only-password", `{"password":"example-secret"}`, http.StatusNoContent)
	expectStatus("PUT", productionPath+"/ai-access", `{"enabled":true}`, http.StatusNoContent)
	// the read-only user cannot be taken away while access is on
	expectStatus("PUT", productionPath, `{"name":"Prod","kind":"postgres","host":"db.example","user":"owner","prod":true}`, http.StatusBadRequest)

	var listing struct {
		Profiles []profileResponse `json:"profiles"`
	}
	decodeRecorder(t, send(handler, "GET", "/api/profiles", "", nil), &listing)
	for _, listed := range listing.Profiles {
		isProduction := listed.ID == production.ID
		if listed.AIAccess != isProduction || listed.HasReadOnlyPassword != isProduction || listed.HasPassword {
			t.Errorf("listed %+v", listed)
		}
	}

	redis := create(`{"name":"Cache","kind":"redis","host":"cache.example"}`)
	expectStatus("PUT", "/api/profiles/"+redis.ID+"/ai-access", `{"enabled":true}`, http.StatusNoContent)
	productionFiles := create(`{"name":"Files","kind":"s3","database":"example","prod":true}`)
	expectStatus("PUT", "/api/profiles/"+productionFiles.ID+"/ai-access", `{"enabled":true}`, http.StatusBadRequest)
	expectStatus("PUT", "/api/profiles/"+productionFiles.ID, `{"name":"Files","kind":"s3","database":"example","prod":true,"readOnlyUser":"EXAMPLEKEYID"}`, http.StatusOK)
	expectStatus("PUT", "/api/profiles/"+productionFiles.ID+"/ai-access", `{"enabled":true}`, http.StatusNoContent)
	expectStatus("PUT", "/api/profiles/"+redis.ID+"/read-only-password", `{"password":"cache-secret"}`, http.StatusNoContent)
	expectStatus("PUT", "/api/profiles/"+redis.ID, `{"name":"Cache","kind":"s3","database":"example","readOnlyUser":"EXAMPLEKEYID"}`, http.StatusOK)
	decodeRecorder(t, send(handler, "GET", "/api/profiles", "", nil), &listing)
	for _, listed := range listing.Profiles {
		if listed.ID == redis.ID && (listed.AIAccess || listed.HasReadOnlyPassword) {
			t.Errorf("after changing the kind: %+v", listed)
		}
	}
	expectStatus("PUT", "/api/profiles/shared-pg/ai-access", `{"enabled":true}`, http.StatusNoContent)
	expectStatus("PUT", "/api/profiles/missing/ai-access", `{"enabled":true}`, http.StatusNotFound)

	expectStatus("DELETE", productionPath, "", http.StatusNoContent)
	current, err := settingsStore.Get()
	if err != nil || current.AllowsAI(production.ID) || !current.AllowsAI("shared-pg") {
		t.Fatalf("settings after deleting: %+v %v", current, err)
	}
	if _, kept := passwords.passwords[core.ReadOnlyUserSecretID(production.ID)]; kept {
		t.Fatal("the read-only password was kept")
	}
}
