package pg

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func TestWriteRights(t *testing.T) {
	ctx := context.Background()
	profile := core.Profile{ID: "rights", Kind: core.KindPostgres, Host: "127.0.0.1", Port: coretest.TestPort(t, "DBPAD_TEST_PG_PORT"), Database: "postgres", User: "dbpad"}
	owner, err := pgx.Connect(ctx, connectionURL(profile, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	execute := func(statements ...string) {
		t.Helper()
		for _, statement := range statements {
			if _, err := owner.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	}
	cleanUp := func() {
		execute("drop schema if exists rights_shop cascade", "drop database if exists rights_db with (force)", "drop role if exists rights_user", "drop role if exists rights_writers")
	}
	cleanUp()
	defer cleanUp()
	execute("create role rights_user login", "create role rights_writers", "create database rights_db")
	profile.Database, profile.User, profile.ReadOnly = "rights_db", "rights_user", true
	owner.Close(ctx)
	ownerProfile := profile
	ownerProfile.User = "dbpad"
	if owner, err = pgx.Connect(ctx, connectionURL(ownerProfile, "", "")); err != nil {
		t.Fatal(err)
	}
	execute("create schema rights_shop", "create table rights_shop.orders (order_id int, note text)", "create table rights_shop.\"Odd name\" (id int)",
		"grant usage on schema rights_shop to rights_user", "grant select on all tables in schema rights_shop to rights_user")

	rightsOf := func(checked core.Profile) string {
		t.Helper()
		openedSource, err := Open(ctx, checked, "", "")
		if err != nil {
			t.Fatal(err)
		}
		rights, err := openedSource.(*Source).WriteRights(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(rights, "; ")
	}
	for _, testCase := range []struct{ statement, want string }{
		{"select 1", ""},
		{"grant update (note) on rights_shop.orders to rights_user", "the data of rights_shop.orders (database rights_db)"},
		{"revoke update (note) on rights_shop.orders from rights_user", ""},
		{"grant insert on all tables in schema rights_shop to rights_writers; grant rights_writers to rights_user", `the data of rights_shop."Odd name", rights_shop.orders (database rights_db)`},
		{"revoke rights_writers from rights_user; grant create on schema rights_shop to rights_user", "create tables in rights_shop (database rights_db)"},
		{"revoke create on schema rights_shop from rights_user; grant create on database rights_db to rights_user", "create schemas (database rights_db)"},
		{"revoke create on database rights_db from rights_user; alter role rights_user createdb", "create users or databases"},
		{"alter role rights_user nocreatedb; grant dbpad to rights_user", "everything: it is a superuser, or can become one"},
	} {
		execute(testCase.statement)
		if rights := rightsOf(profile); rights != testCase.want {
			t.Errorf("after %q: %q, want %q", testCase.statement, rights, testCase.want)
		}
	}
	// AI tools may query any database, so a clean default one is not enough
	execute("revoke dbpad from rights_user", "grant insert on rights_shop.orders to rights_user")
	elsewhere := profile
	elsewhere.Database = "postgres"
	if rights := rightsOf(elsewhere); rights != "the data of rights_shop.orders (database rights_db)" {
		t.Errorf("from another database: %q", rights)
	}
	execute("revoke connect on database rights_db from public")
	if rights := rightsOf(elsewhere); rights != "" {
		t.Errorf("in a database it cannot open: %q", rights)
	}
	stopped, stop := context.WithCancel(ctx)
	openedSource, err := Open(ctx, elsewhere, "", "")
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err := openedSource.(*Source).WriteRights(stopped); err == nil {
		t.Error("an unfinished check must be an error")
	}
	owner.Close(ctx)
	ownerProfile.Database = "postgres"
	if owner, err = pgx.Connect(ctx, connectionURL(ownerProfile, "", "")); err != nil {
		t.Fatal(err)
	}
}
