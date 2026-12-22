package pg

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

// TestExplorerTimingsLargeSchema measures the explorer on a synthetic schema
// with 2,000 tables and 1,000 functions. Opt-in: DBPAD_TEST_BIG=1.
func TestExplorerTimingsLargeSchema(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	if os.Getenv("DBPAD_TEST_BIG") == "" {
		t.Skip("DBPAD_TEST_BIG not set")
	}
	admin := adminConnection(t, "postgres")
	execScript(t, admin, "drop database if exists dbpad_explorer_big with (force)")
	execScript(t, admin, "create database dbpad_explorer_big")
	bigConnection := adminConnection(t, "dbpad_explorer_big")
	var script strings.Builder
	script.WriteString("create schema big;\n")
	for index := 0; index < 2000; index++ {
		fmt.Fprintf(&script, "create table big.table_%04d (id int primary key, payload text);\n", index)
	}
	for index := 0; index < 1000; index++ {
		fmt.Fprintf(&script, "create function big.func_%04d(a int) returns int language sql as 'select a';\n", index)
	}
	execScript(t, bigConnection, script.String())
	execScript(t, bigConnection, "analyze")

	profile := core.Profile{ID: "pg-big", Name: "big", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	openedSource, err := Open(context.Background(), profile, "", "dbpad_explorer_big")
	if err != nil {
		t.Fatal(err)
	}
	source := openedSource.(*Source)
	timed := func(label string, run func() error) {
		var best time.Duration
		for attempt := 0; attempt < 3; attempt++ {
			startedAt := time.Now()
			if err := run(); err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(startedAt); attempt == 0 || elapsed < best {
				best = elapsed
			}
		}
		t.Logf("TIMING %-28s %d ms (best of 3, includes a fresh connection)", label, best.Milliseconds())
	}
	timed("schemas (counts)", func() error { _, err := source.ListSchemas(context.Background(), false); return err })
	timed("objects big (3000 objects)", func() error {
		result, err := source.ListObjects(context.Background(), core.ObjectsRequest{Schema: "big"})
		if len(result.Schemas) == 1 && len(result.Schemas[0].Objects) != 3000 {
			t.Errorf("got %d objects", len(result.Schemas[0].Objects))
		}
		return err
	})
	timed("search common 'a'", func() error {
		_, err := source.Search(context.Background(), core.SearchRequest{Query: "a"})
		return err
	})
	timed("search rare 'table_1999'", func() error {
		_, err := source.Search(context.Background(), core.SearchRequest{Query: "table_1999"})
		return err
	})
	timed("search 'func_05'", func() error {
		_, err := source.Search(context.Background(), core.SearchRequest{Query: "func_05"})
		return err
	})
	fixture := explorerFixture(t)
	timed("objects fixture schema fx", func() error {
		_, err := fixture.ListObjects(context.Background(), core.ObjectsRequest{Schema: "fx"})
		return err
	})
}
