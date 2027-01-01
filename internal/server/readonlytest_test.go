package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/profiles"
)

func TestConnectionTestAsReadOnlyUser(t *testing.T) {
	var openedAs []string
	opener := func(_ context.Context, profile core.Profile, password string, _ string) (core.Source, error) {
		openedAs = append(openedAs, profile.User+"/"+password+"/"+profile.AWSProfile)
		if password == "wrong" {
			return nil, errors.New("password authentication failed")
		}
		if profile.Kind == core.KindS3 {
			return struct{ core.Source }{checkedSource{}}, nil
		}
		return checkedSource{rights: []string{"create schemas"}}, nil
	}
	registry, err := profiles.NewRegistry("", filepath.Join(t.TempDir(), "personal.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	handler := New(Config{Passwords: fakePasswords{map[string]string{"shop": "main-secret", "shop:read-only": "reader-secret"}},
		Openers:     map[core.Kind]core.Opener{core.KindPostgres: opener, core.KindS3: opener},
		ProfileByID: registry.ByID, Registry: registry})
	const postgres = `"name":"t","kind":"postgres","host":"h","port":1,"database":"d","user":"main","readOnlyUser":"reader"`
	for _, testCase := range []struct {
		body, openedAs, want string
		status               int
	}{
		{`{` + postgres + `,"id":"shop"}`, "main/main-secret/", `"ok":true`, http.StatusOK},
		{`{` + postgres + `,"id":"shop","asReadOnlyUser":true}`, "reader/reader-secret/", `"readOnlyCheck":{"checked":true,"canChange":["create schemas"]}`, http.StatusOK},
		{`{` + postgres + `,"id":"shop","asReadOnlyUser":true,"password":"typed"}`, "reader/typed/", `"ok":true`, http.StatusOK},
		{`{` + postgres + `,"asReadOnlyUser":true}`, "reader//", `"ok":true`, http.StatusOK},
		{`{` + postgres + `,"asReadOnlyUser":true,"password":"wrong"}`, "reader/wrong/", `"message":"password authentication failed"`, http.StatusOK},
		{`{"name":"t","kind":"postgres","host":"h","port":1,"database":"d","user":"main","asReadOnlyUser":true}`, "", "no read-only user", http.StatusBadRequest},
		{`{"name":"t","kind":"s3","database":"bucket","awsProfile":"work","readOnlyUser":"KEY","asReadOnlyUser":true,"password":"s"}`, "KEY/s/", `"ok":true`, http.StatusOK},
	} {
		openedAs = nil
		recorder := send(handler, "POST", "/api/profiles/test", testCase.body, nil)
		if recorder.Code != testCase.status || !strings.Contains(recorder.Body.String(), testCase.want) || strings.Join(openedAs, " ") != testCase.openedAs {
			t.Errorf("%s: %d %s, opened as %q", testCase.body, recorder.Code, recorder.Body, openedAs)
		}
		if !strings.Contains(testCase.body, "asReadOnlyUser") && strings.Contains(recorder.Body.String(), "readOnlyCheck") {
			t.Errorf("rights of the main user were read: %s", recorder.Body)
		}
	}
}
