package ch

import (
	"context"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

func TestEstimateRead(t *testing.T) {
	profile := core.Profile{ID: "ch", Kind: core.KindClickHouse, Host: "127.0.0.1", Port: coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT"),
		Protocol: "http", Database: "default", User: "default"}
	source, err := Open(context.Background(), profile, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	connection := source.(*Source).connection
	ctx := context.Background()
	for _, statement := range []string{
		"drop table if exists dbpad_estimate", "create table dbpad_estimate (id UInt64) engine MergeTree order by id",
		"insert into dbpad_estimate select number from numbers(100000)",
	} {
		if err := connection.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	defer connection.Exec(ctx, "drop table dbpad_estimate")
	estimator := source.(core.ReadEstimator)
	full, err := estimator.EstimateRead(ctx, "select sum(id) from dbpad_estimate")
	if err != nil || len(full) != 1 || full[0].Rows != 100000 || full[0].Table != "dbpad_estimate" {
		t.Fatalf("full read: %v %+v", err, full)
	}
	filtered, err := estimator.EstimateRead(ctx, "select sum(id) from dbpad_estimate where id < 10")
	if err != nil || len(filtered) != 1 || filtered[0].Rows >= full[0].Rows {
		t.Errorf("a filter on the sorting key reads less: %v %+v", err, filtered)
	}
	if _, err := estimator.EstimateRead(ctx, "insert into dbpad_estimate values (1)"); err == nil {
		t.Error("only reads can be estimated")
	}
}
