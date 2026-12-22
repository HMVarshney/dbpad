package server

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/profiles"
	"dbpad/internal/source/ch"
	"dbpad/internal/source/pg"
	redissource "dbpad/internal/source/redis"
	"dbpad/internal/store"
)

type closeRecordingRunner struct {
	fakeRunner
	closedProfileIDs *[]string
}

func (runner closeRecordingRunner) CloseProfile(profileID string) {
	*runner.closedProfileIDs = append(*runner.closedProfileIDs, profileID)
}

type managementFixture struct {
	handler          http.Handler
	passwords        fakePasswords
	closedProfileIDs *[]string
}

func newManagementFixture(t *testing.T) managementFixture {
	t.Helper()
	directory := t.TempDir()
	sharedPath := filepath.Join(directory, "shared.yaml")
	writeSharedFile(t, sharedPath)
	registry, err := profiles.NewRegistry(sharedPath, filepath.Join(directory, "personal.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	historyStore, err := store.Open(filepath.Join(directory, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = historyStore.Close() })
	passwords := fakePasswords{map[string]string{}}
	closedProfileIDs := &[]string{}
	handler := New(Config{
		Runner:       closeRecordingRunner{closedProfileIDs: closedProfileIDs},
		ListProfiles: registry.List,
		ProfileByID:  registry.ByID,
		Registry:     registry,
		Openers:      map[core.Kind]core.Opener{core.KindPostgres: pg.Open, core.KindClickHouse: ch.Open, core.KindRedis: redissource.Open},
		Passwords:    passwords,
		History:      historyStore,
		StaticFiles:  fstest.MapFS{"index.html": {Data: []byte("x")}},
	})
	return managementFixture{handler: handler, passwords: passwords, closedProfileIDs: closedProfileIDs}
}

func writeSharedFile(t *testing.T, path string) {
	t.Helper()
	content := "profiles:\n  - {id: shared-pg, name: Shared PG, kind: postgres, host: pg.internal}\n"
	if err := writeTestFile(path, content); err != nil {
		t.Fatal(err)
	}
}

func listedProfileIDs(t *testing.T, handler http.Handler) []string {
	t.Helper()
	var listing struct {
		Profiles []struct {
			ID          string `json:"id"`
			HasPassword bool   `json:"hasPassword"`
		} `json:"profiles"`
	}
	decodeRecorder(t, send(handler, "GET", "/api/profiles", "", nil), &listing)
	var profileIDs []string
	for _, profile := range listing.Profiles {
		profileIDs = append(profileIDs, profile.ID)
	}
	return profileIDs
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func TestProfileLifecycleAndPasswords(t *testing.T) {
	fixture := newManagementFixture(t)
	handler := fixture.handler

	created := send(handler, "POST", "/api/profiles", `{"name":"Prod PG","kind":"postgres","host":"db.example","port":5432,"prod":true,"password":"s3cret"}`, nil)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	if strings.Contains(created.Body.String(), "s3cret") {
		t.Error("response leaks the password")
	}
	var createdProfile struct {
		ID          string `json:"id"`
		Origin      string `json:"origin"`
		ReadOnly    bool   `json:"readOnly"`
		HasPassword bool   `json:"hasPassword"`
	}
	decodeRecorder(t, created, &createdProfile)
	if createdProfile.Origin != "personal" || !createdProfile.ReadOnly || !createdProfile.HasPassword {
		t.Fatalf("created %+v", createdProfile)
	}
	profileID := createdProfile.ID
	if fixture.passwords.passwords[profileID] != "s3cret" || !contains(listedProfileIDs(t, handler), profileID) {
		t.Fatal("password not stored or profile not listed")
	}

	// Omitted password keeps the stored one; sessions are closed.
	updated := send(handler, "PUT", "/api/profiles/"+profileID, `{"name":"Prod PG 2","kind":"postgres","host":"db2.example","readOnly":false}`, nil)
	if updated.Code != http.StatusOK || fixture.passwords.passwords[profileID] != "s3cret" {
		t.Fatalf("update keep: %d %s", updated.Code, updated.Body)
	}
	if !contains(*fixture.closedProfileIDs, profileID) {
		t.Error("update did not close the profile's sessions")
	}
	// Value replaces.
	send(handler, "PUT", "/api/profiles/"+profileID, `{"name":"Prod PG 2","kind":"postgres","host":"db2.example","password":"new"}`, nil)
	if fixture.passwords.passwords[profileID] != "new" {
		t.Error("password not replaced")
	}
	// Empty string deletes.
	send(handler, "PUT", "/api/profiles/"+profileID, `{"name":"Prod PG 2","kind":"postgres","host":"db2.example","password":""}`, nil)
	if _, stillStored := fixture.passwords.passwords[profileID]; stillStored {
		t.Error("password not deleted")
	}
	send(handler, "PUT", "/api/profiles/"+profileID+"/password", `{"password":"again"}`, nil)

	if response := send(handler, "DELETE", "/api/profiles/"+profileID, "", nil); response.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", response.Code, response.Body)
	}
	if _, stillStored := fixture.passwords.passwords[profileID]; stillStored {
		t.Error("delete left the keychain password")
	}
	if contains(listedProfileIDs(t, handler), profileID) {
		t.Error("deleted profile still listed")
	}
	if response := send(handler, "DELETE", "/api/profiles/"+profileID, "", nil); response.Code != http.StatusNotFound {
		t.Errorf("second delete: %d", response.Code)
	}
}

func TestProfileManagementErrors(t *testing.T) {
	fixture := newManagementFixture(t)
	handler := fixture.handler
	body := `{"name":"x","kind":"postgres","host":"h"}`
	if response := send(handler, "PUT", "/api/profiles/shared-pg", body, nil); response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "shared") {
		t.Errorf("update shared: %d %s", response.Code, response.Body)
	}
	if response := send(handler, "DELETE", "/api/profiles/shared-pg", "", nil); response.Code != http.StatusForbidden {
		t.Errorf("delete shared: %d", response.Code)
	}
	for description, invalidBody := range map[string]string{
		"missing name": `{"kind":"postgres","host":"h"}`,
		"bad kind":     `{"name":"a","kind":"mysql","host":"h"}`,
		"missing host": `{"name":"a","kind":"postgres"}`,
		"bad port":     `{"name":"a","kind":"postgres","host":"h","port":99999}`,
		"bad protocol": `{"name":"a","kind":"clickhouse","host":"h","protocol":"x"}`,
		"duplicate":    `{"name":"SHARED pg","kind":"postgres","host":"h"}`,
		"bad json":     `{`,
	} {
		if response := send(handler, "POST", "/api/profiles", invalidBody, nil); response.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", description, response.Code, response.Body)
		}
	}
	if response := send(handler, "PUT", "/api/profiles/missing", body, nil); response.Code != http.StatusNotFound {
		t.Errorf("update unknown: %d", response.Code)
	}
}

type testResult struct {
	OK            bool   `json:"ok"`
	ServerVersion string `json:"serverVersion"`
	LatencyMs     int64  `json:"latencyMs"`
	Warning       string `json:"warning"`
	Message       string `json:"message"`
}

func runConnectionTest(t *testing.T, handler http.Handler, body string) testResult {
	t.Helper()
	response := send(handler, "POST", "/api/profiles/test", body, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("test endpoint: %d %s", response.Code, response.Body)
	}
	var result testResult
	decodeRecorder(t, response, &result)
	return result
}

func TestConnectionTestAgainstPostgres(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	handler := newManagementFixture(t).handler
	result := runConnectionTest(t, handler, `{"name":"t","kind":"postgres","host":"127.0.0.1","port":`+strconv.Itoa(port)+`,"database":"postgres","user":"dbpad"}`)
	if !result.OK || result.ServerVersion == "" {
		t.Fatalf("result %+v", result)
	}
	failed := runConnectionTest(t, handler, `{"name":"t","kind":"postgres","host":"127.0.0.1","port":1,"database":"postgres","user":"dbpad"}`)
	if failed.OK || failed.Message == "" {
		t.Fatalf("wrong port should fail with a message: %+v", failed)
	}
}

func TestConnectionTestAgainstClickHouse(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT")
	handler := newManagementFixture(t).handler
	result := runConnectionTest(t, handler, `{"name":"t","kind":"clickhouse","host":"127.0.0.1","port":`+strconv.Itoa(port)+`,"protocol":"http","user":"default"}`)
	if !result.OK || result.ServerVersion == "" {
		t.Fatalf("result %+v", result)
	}
	if !strings.HasPrefix(result.ServerVersion, "25.8.") && !strings.Contains(result.Warning, "dbpad supports ClickHouse 25.8; server is "+result.ServerVersion) {
		t.Errorf("expected a version warning, got %+v", result)
	}
	failed := runConnectionTest(t, handler, `{"name":"t","kind":"clickhouse","host":"127.0.0.1","port":1,"protocol":"http","user":"default"}`)
	if failed.OK || failed.Message == "" {
		t.Fatalf("wrong port should fail with a message: %+v", failed)
	}
}

func TestConnectionTestValidationAndFailureWithoutServers(t *testing.T) {
	handler := newManagementFixture(t).handler
	if response := send(handler, "POST", "/api/profiles/test", `{"name":"t","kind":"postgres"}`, nil); response.Code != http.StatusBadRequest {
		t.Errorf("missing host: %d", response.Code)
	}
	failed := runConnectionTest(t, handler, `{"name":"t","kind":"postgres","host":"127.0.0.1","port":1,"database":"postgres","user":"u"}`)
	if failed.OK || failed.Message == "" {
		t.Fatalf("%+v", failed)
	}
}
