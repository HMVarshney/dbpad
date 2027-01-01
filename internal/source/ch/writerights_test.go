package ch

import (
	"context"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func TestWritingGrants(t *testing.T) {
	for _, testCase := range []struct {
		grants []string
		want   string
	}{
		{[]string{"GRANT SELECT ON *.* TO reader", "GRANT SHOW TABLES, CREATE TEMPORARY TABLE, dictGet, S3, URL ON *.* TO reader", "GRANT reading TO reader"}, ""},
		{[]string{"GRANT SELECT(a, b), INSERT(a, b) ON shop.orders TO u"}, "INSERT on shop.orders"},
		{[]string{"GRANT ALL ON *.* TO u WITH GRANT OPTION"}, "ALL on *.*"},
		{[]string{"GRANT SELECT, INSERT, ALTER UPDATE, DROP TABLE, TRUNCATE ON shop.* TO u"}, "INSERT, ALTER UPDATE, DROP TABLE, and more on shop.*"},
		{[]string{"REVOKE INSERT ON shop.secret FROM u"}, ""},
	} {
		if got := strings.Join(writingGrants(testCase.grants), "; "); got != testCase.want {
			t.Errorf("%q: %q, want %q", testCase.grants, got, testCase.want)
		}
	}
}

func TestWriteRights(t *testing.T) {
	owner := core.Profile{ID: "rights", Kind: core.KindClickHouse, Host: "127.0.0.1", Port: coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT"), Database: "default", User: "default", Protocol: "http"}
	createRestrictedUsers(t, owner)
	opened, err := Open(context.Background(), owner, "", "")
	if err != nil {
		t.Fatal(err)
	}
	source := opened.(*Source)
	defer source.Close()
	cleanUp := func() {
		_ = source.connection.Exec(context.Background(), "drop user if exists dbpad_test_guarded")
		_ = source.connection.Exec(context.Background(), "drop role if exists dbpad_test_writing")
	}
	cleanUp()
	defer cleanUp()
	rightsOf := func(user string) string {
		t.Helper()
		profile := owner
		profile.User, profile.ReadOnly = user, true
		openedSource, err := Open(context.Background(), profile, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer openedSource.Close()
		rights, err := openedSource.(*Source).WriteRights(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(rights, "; ")
	}
	if rights := rightsOf("dbpad_test_reader"); rights != "" {
		t.Errorf("reader: %q", rights)
	}
	for _, statement := range []string{"create role dbpad_test_writing", "grant insert on default.* to dbpad_test_writing", "grant dbpad_test_writing to dbpad_test_reader",
		"create user dbpad_test_guarded identified with no_password settings readonly = 2", "grant select, insert on default.* to dbpad_test_guarded"} {
		if err := source.connection.Exec(context.Background(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if rights := rightsOf("dbpad_test_reader"); rights != "INSERT on default.*" {
		t.Errorf("through a role: %q", rights)
	}
	if rights := rightsOf("dbpad_test_guarded"); rights != "" {
		t.Errorf("read-only by its own settings: %q", rights)
	}
}
