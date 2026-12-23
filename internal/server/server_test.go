package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

type fakeRunner struct{}

func (fakeRunner) Run(context.Context, string, string, string, core.QueryRequest, core.ResultSink) (core.QuerySummary, error) {
	return core.QuerySummary{}, nil
}
func (fakeRunner) WithSession(context.Context, string, string, string, func(core.SQLSession) error) error {
	return nil
}
func (fakeRunner) Cancel(context.Context, string) error { return nil }
func (fakeRunner) CloseSession(string)                  {}
func (fakeRunner) CloseProfile(string)                  {}

type fakePasswords struct{ passwords map[string]string }

func (fake fakePasswords) Password(profileID string) (string, error) {
	return fake.passwords[profileID], nil
}
func (fake fakePasswords) SetPassword(profileID string, password string) error {
	fake.passwords[profileID] = password
	return nil
}
func (fake fakePasswords) DeletePassword(profileID string) error {
	delete(fake.passwords, profileID)
	return nil
}

func newTestHandler(t *testing.T, runner QueryRunner, profiles []core.Profile, passwords fakePasswords) http.Handler {
	t.Helper()
	historyStore, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = historyStore.Close() })
	return New(Config{
		Runner:       runner,
		ListProfiles: func() []core.Profile { return profiles },
		ProfileByID: func(profileID string) (core.Profile, bool) {
			for _, profile := range profiles {
				if profile.ID == profileID {
					return profile, true
				}
			}
			return core.Profile{}, false
		},
		Passwords: passwords,
		History:   historyStore,
		StaticFiles: fstest.MapFS{
			"index.html":    {Data: []byte("<html>app</html>")},
			"assets/app.js": {Data: []byte("console.log(1)")},
		},
	})
}

func send(handler http.Handler, method string, path string, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if mutate != nil {
		mutate(request)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func defaultHandler(t *testing.T) http.Handler {
	return newTestHandler(t, fakeRunner{}, []core.Profile{{ID: "p1", Name: "P1", Kind: core.KindPostgres}}, fakePasswords{map[string]string{}})
}

func TestAPIResponseHeaders(t *testing.T) {
	handler := defaultHandler(t)
	response := send(handler, "GET", "/api/profiles", "", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache-control %q, want no-store", response.Header().Get("Cache-Control"))
	}
	if response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff missing")
	}
}

func TestStaticFiles(t *testing.T) {
	handler := defaultHandler(t)
	response := send(handler, "GET", "/", "", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "app") || response.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("index: %d csp=%q", response.Code, response.Header().Get("Content-Security-Policy"))
	}
	if response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff missing")
	}
	if response := send(handler, "GET", "/some/route", "", nil); !strings.Contains(response.Body.String(), "app") {
		t.Errorf("fallback: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "GET", "/assets/app.js", "", nil); !strings.Contains(response.Body.String(), "console") {
		t.Errorf("asset: %d", response.Code)
	}
	if response := send(handler, "GET", "/assets/missing.js", "", nil); response.Code != http.StatusNotFound {
		t.Errorf("missing asset: %d", response.Code)
	}
}

func TestStatementsUseUTF16Offsets(t *testing.T) {
	handler := defaultHandler(t)
	sql := "select 'héllo 😀'; select 2"
	// "select 'héllo 😀';" is 18 UTF-16 units (the emoji is 2), 20 bytes.
	response := send(handler, "POST", "/api/statements", `{"sql":"select 'héllo 😀'; select 2","kind":"postgres","offset":22}`, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	var parsed struct {
		Statements []statementJSON `json:"statements"`
		Current    *statementJSON  `json:"current"`
	}
	decodeRecorder(t, response, &parsed)
	if len(parsed.Statements) != 2 {
		t.Fatalf("statements: %+v", parsed.Statements)
	}
	first, second := parsed.Statements[0], parsed.Statements[1]
	jsUnits := func(text string) []uint16 { return utf16Encode(text) }
	if first.Start != 0 || first.End != 17 {
		t.Errorf("first: %+v", first)
	}
	if second.Start != 19 || second.End != 27 {
		t.Errorf("second: %+v", second)
	}
	if got := string(utf16Decode(jsUnits(sql)[second.Start:second.End])); got != "select 2" {
		t.Errorf("second slice in JS units = %q", got)
	}
	if parsed.Current == nil || parsed.Current.Text != "select 2" {
		t.Errorf("current: %+v", parsed.Current)
	}
	// Offset 16 is just before the closing quote of the first statement.
	response = send(handler, "POST", "/api/statements", `{"sql":"select 'héllo 😀'; select 2","kind":"postgres","offset":15}`, nil)
	decodeRecorder(t, response, &parsed)
	if parsed.Current == nil || parsed.Current.Start != 0 {
		t.Errorf("current at 15: %+v", parsed.Current)
	}
}

func TestOffsetConversionRoundTrip(t *testing.T) {
	text := "a😀é"
	if got := utf16OffsetToByteOffset(text, 3); got != 5 {
		t.Errorf("utf16 3 -> byte %d, want 5", got)
	}
	if got := byteOffsetToUTF16Offset(text, 5); got != 3 {
		t.Errorf("byte 5 -> utf16 %d, want 3", got)
	}
	if got := utf16OffsetToByteOffset(text, 100); got != len(text) {
		t.Errorf("past end: %d", got)
	}
}

func TestPasswordEndpoint(t *testing.T) {
	passwords := fakePasswords{map[string]string{}}
	handler := newTestHandler(t, fakeRunner{}, []core.Profile{{ID: "p1", Name: "P1", Kind: core.KindPostgres}}, passwords)
	if response := send(handler, "PUT", "/api/profiles/nope/password", `{"password":"x"}`, nil); response.Code != http.StatusNotFound {
		t.Errorf("unknown profile: %d", response.Code)
	}
	if response := send(handler, "PUT", "/api/profiles/p1/password", `{"password":"hunter2"}`, nil); response.Code != http.StatusNoContent {
		t.Errorf("set: %d", response.Code)
	}
	response := send(handler, "GET", "/api/profiles", "", nil)
	if !strings.Contains(response.Body.String(), `"hasPassword":true`) || strings.Contains(response.Body.String(), "hunter2") {
		t.Errorf("profiles: %s", response.Body.String())
	}
	if response := send(handler, "GET", "/api/profiles/p1/password", "", nil); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"hunter2"`) || response.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("get: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "GET", "/api/profiles/nope/password", "", nil); response.Code != http.StatusNotFound {
		t.Errorf("get unknown profile: %d", response.Code)
	}
	if response := send(handler, "PUT", "/api/profiles/p1/password", `{"password":""}`, nil); response.Code != http.StatusNoContent {
		t.Errorf("delete: %d", response.Code)
	}
	if _, stillSet := passwords.passwords["p1"]; stillSet {
		t.Error("password not deleted")
	}
}
