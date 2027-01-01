package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"dbpad/internal/core"
)

type checkedSource struct {
	core.Source
	rights []string
}

func (checkedSource) Close() error { return nil }
func (source checkedSource) WriteRights(context.Context) ([]string, error) {
	return source.rights, nil
}

func TestCheckReadOnlyUserConnectsAsThatUserOnly(t *testing.T) {
	var openedAs []string
	opener := func(_ context.Context, profile core.Profile, password string, _ string) (core.Source, error) {
		openedAs = append(openedAs, profile.User+"/"+password)
		if !profile.ReadOnly {
			t.Error("not opened read-only")
		}
		if profile.ID == "down" {
			return nil, errors.New("connection refused")
		}
		return checkedSource{rights: []string{"the data of public.orders"}}, nil
	}
	handler := New(Config{Passwords: fakePasswords{map[string]string{"shop": "main-secret", "shop:read-only": "reader-secret"}},
		Openers: map[core.Kind]core.Opener{core.KindPostgres: opener, core.KindRedis: opener, core.KindS3: opener},
		ProfileByID: func(profileID string) (core.Profile, bool) {
			profile := core.Profile{ID: profileID, Kind: core.KindPostgres, User: "main", ReadOnlyUser: "reader"}
			switch profileID {
			case "same-user":
				profile.ReadOnlyUser = ""
			case "redis":
				profile.Kind = core.KindRedis
			case "bucket":
				profile.Kind = core.KindS3
			case "gone":
				return core.Profile{}, false
			}
			return profile, true
		}})
	for _, testCase := range []struct {
		profileID, want string
		status          int
	}{
		{"shop", `{"checked":true,"canChange":["the data of public.orders"]}`, http.StatusOK},
		{"down", `{"checked":false,"canChange":[],"message":"connection refused"}`, http.StatusOK},
		{"same-user", `{"checked":false,"canChange":[]}`, http.StatusOK},
		{"redis", `{"checked":true,"canChange":["the data of public.orders"]}`, http.StatusOK},
		{"bucket", `{"checked":false,"canChange":[]}`, http.StatusOK},
		{"gone", "unknown profile", http.StatusNotFound},
	} {
		recorder := send(handler, "POST", "/api/profiles/"+testCase.profileID+"/ai-access/check", "{}", nil)
		if recorder.Code != testCase.status || !strings.Contains(recorder.Body.String(), testCase.want) {
			t.Errorf("%s: %d %s", testCase.profileID, recorder.Code, recorder.Body)
		}
	}
	if got := strings.Join(openedAs, " "); got != "reader/reader-secret reader/ reader/" {
		t.Errorf("opened as %q", got)
	}
}
