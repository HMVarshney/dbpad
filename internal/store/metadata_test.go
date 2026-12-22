package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"dbpad/internal/core"
)

func TestMetadataRoundTripSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meta.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	refreshedAt := time.UnixMilli(1700000000123)
	entries := []core.IndexEntry{
		{Database: "shop", Kind: core.ObjectTable, Name: "weird\tname\n\"x", Engine: "MergeTree"},
		{Database: "shop", Kind: core.ObjectView, Name: "v", Engine: "View"},
	}
	for _, database := range []string{"shop", "gone", ""} {
		if err := first.SaveNameIndexSlice(ctx, "p1", core.IndexSlice{Database: database, RefreshedAt: refreshedAt, Entries: entries}); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.SaveNameIndexSlice(ctx, "p2", core.IndexSlice{Database: "other", RefreshedAt: refreshedAt}); err != nil {
		t.Fatal(err)
	}
	if err := first.SaveListing(ctx, "p1", "shop", "", "objects", []byte(`{"a":1}`), refreshedAt); err != nil {
		t.Fatal(err)
	}
	if err := first.SaveListing(ctx, "p1", "shop", "public", "objects", []byte(`{"b":1}`), refreshedAt); err != nil {
		t.Fatal(err)
	}
	if err := first.SaveListing(ctx, "p1", "", "", "databases", []byte(`{"c":1}`), refreshedAt); err != nil {
		t.Fatal(err)
	}
	_ = first.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	slices, err := reopened.LoadNameIndex(ctx, "p1")
	if err != nil || len(slices) != 3 {
		t.Fatalf("load: %v %d", err, len(slices))
	}
	for _, slice := range slices {
		if !slice.RefreshedAt.Equal(refreshedAt) || len(slice.Entries) != 2 || slice.Entries[0] != (core.IndexEntry{Database: slice.Database, Kind: core.ObjectTable, Name: "weird\tname\n\"x", Engine: "MergeTree"}) {
			t.Errorf("slice %q: %+v", slice.Database, slice)
		}
	}
	if slices, _ := reopened.LoadNameIndex(ctx, "p2"); len(slices) != 1 {
		t.Errorf("other profile touched: %d", len(slices))
	}

	payload, cachedAt, found, err := reopened.LoadListing(ctx, "p1", "shop", "", "objects")
	if err != nil || !found || string(payload) != `{"a":1}` || !cachedAt.Equal(refreshedAt) {
		t.Errorf("listing: %v %v %s %v", err, found, payload, cachedAt)
	}
	if err := reopened.DeleteListings(ctx, "p1", "shop", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := reopened.LoadListing(ctx, "p1", "shop", "", "objects"); found {
		t.Error("DeleteListings should remove the exact database+schema")
	}
	if _, _, found, _ := reopened.LoadListing(ctx, "p1", "shop", "public", "objects"); !found {
		t.Error("DeleteListings must not remove other schemas")
	}
	if err := reopened.DeleteDatabaseListings(ctx, "p1", "shop"); err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := reopened.LoadListing(ctx, "p1", "shop", "public", "objects"); found {
		t.Error("DeleteDatabaseListings should remove every schema of the database")
	}
	if _, _, found, _ := reopened.LoadListing(ctx, "p1", "", "", "databases"); !found {
		t.Error("the database list is not a database listing")
	}
	if err := reopened.DeleteAllListings(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := reopened.LoadListing(ctx, "p1", "", "", "databases"); found {
		t.Error("DeleteAllListings left rows")
	}
	if err := reopened.DeleteNameIndex(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	if slices, _ := reopened.LoadNameIndex(ctx, "p1"); len(slices) != 0 {
		t.Error("DeleteNameIndex left rows")
	}
}
