package ch

import (
	"context"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

// createRestrictedUsers makes one user with SELECT rights and one with readonly = 1; the test is skipped where users cannot be stored.
func createRestrictedUsers(t *testing.T, owner core.Profile) {
	t.Helper()
	opened, err := Open(context.Background(), owner, "", "")
	if err != nil {
		t.Fatal(err)
	}
	source := opened.(*Source)
	t.Cleanup(func() { _ = source.Close() })
	execute := func(statement string) error { return source.connection.Exec(context.Background(), statement) }
	if err := execute("create user or replace dbpad_test_reader identified with no_password"); err != nil {
		if strings.Contains(err.Error(), "code: 514") || strings.Contains(err.Error(), "code: 497") {
			t.Skip("this server cannot store users")
		}
		t.Fatal(err)
	}
	for _, statement := range []string{
		"create user or replace dbpad_test_strict identified with no_password settings readonly = 1",
		"create table if not exists default.reader_events (event_id UInt64) engine = MergeTree order by event_id",
		"grant select on default.* to dbpad_test_reader",
	} {
		if err := execute(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	t.Cleanup(func() {
		for _, statement := range []string{"drop user if exists dbpad_test_reader, dbpad_test_strict", "drop table if exists default.reader_events"} {
			if err := execute(statement); err != nil {
				t.Errorf("%s: %v", statement, err)
			}
		}
	})
}

func TestUserWithOnlySelectRights(t *testing.T) {
	ports := map[string]int{"http": coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT"), "native": coretest.TestPort(t, "DBPAD_TEST_CH_PORT")}
	profile := core.Profile{ID: "reader", Name: "reader", Kind: core.KindClickHouse, Host: "127.0.0.1", Database: "default", User: "default"}
	profile.Protocol, profile.Port = "http", ports["http"]
	// over native the server takes a parameter named like a setting for that setting; needs no users
	nativeOwner := profile
	nativeOwner.Protocol, nativeOwner.Port = "native", ports["native"]
	openedAsOwner, err := Open(context.Background(), nativeOwner, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer openedAsOwner.Close()
	if _, err := openedAsOwner.(*Source).ListObjects(context.Background(), core.ObjectsRequest{Database: "default"}); err != nil {
		t.Errorf("list tables over native: %v", err)
	}
	if _, err := openedAsOwner.(*Source).Search(context.Background(), core.SearchRequest{Database: "default", Query: "reader"}); err != nil {
		t.Errorf("search over native: %v", err)
	}

	createRestrictedUsers(t, profile)
	for protocol, port := range ports {
		reader := profile
		reader.Protocol, reader.Port, reader.User, reader.ReadOnly = protocol, port, "dbpad_test_reader", true
		opened, err := Open(context.Background(), reader, "", "")
		if err != nil {
			t.Fatalf("%s: %v", protocol, err)
		}
		if _, err := opened.(*Source).ListObjects(context.Background(), core.ObjectsRequest{Database: "default"}); err != nil {
			t.Errorf("%s: list tables: %v", protocol, err)
		}
		description, err := opened.(*Source).DescribeObject(context.Background(), core.ObjectRef{Kind: core.ObjectTable, Database: "default", Schema: "default", Name: "reader_events"})
		if err != nil || len(description.Columns) != 1 {
			t.Errorf("%s: describe: %+v %v", protocol, description, err)
		}
		_ = opened.Close()

		strict := reader
		strict.User = "dbpad_test_strict"
		if _, err := Open(context.Background(), strict, "", ""); err == nil || !strings.Contains(err.Error(), "use a user with only SELECT grants") {
			t.Errorf("%s: readonly = 1: %v", protocol, err)
		}
	}
}
