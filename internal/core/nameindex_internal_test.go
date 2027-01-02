package core

import (
	"fmt"
	"runtime"
	"testing"
	"time"
)

// syntheticIndex builds 200 databases x 1,000 tables.
func syntheticIndex() *nameIndex {
	prefixes := []string{"events", "orders", "users", "sessions", "metrics", "logs", "sku", "price", "stock", "brand"}
	index := newNameIndex()
	for databaseNumber := range 200 {
		database := fmt.Sprintf("bigdb_%03d", databaseNumber)
		entries := make([]IndexEntry, 1000)
		for tableNumber := range entries {
			entries[tableNumber] = IndexEntry{Database: database, Kind: ObjectTable, Name: fmt.Sprintf("%s_%03d_%04d", prefixes[tableNumber%10], databaseNumber, tableNumber), Engine: "MergeTree"}
		}
		index.publish(index.buildSlice(database, time.Now(), entries))
	}
	index.publish(index.buildSlice("bigdb_137", time.Now(), append([]IndexEntry{{Database: "bigdb_137", Kind: ObjectTable, Name: "unique_marker_xyz"}}, index.entriesForTest("bigdb_137")...)))
	return index
}

func (index *nameIndex) entriesForTest(database string) []IndexEntry {
	slice := index.slices[database]
	entries := make([]IndexEntry, len(slice.names))
	for position, name := range slice.names {
		entries[position] = IndexEntry{Database: database, Kind: AllObjectKinds[slice.kinds[position]], Name: name, Engine: "MergeTree"}
	}
	return entries
}

// TestSearchLatencyOnSyntheticIndex checks search over 200,000 entries stays
// well under the 50 ms target and reports the numbers.
func TestSearchLatencyOnSyntheticIndex(t *testing.T) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	startedBuilding := time.Now()
	index := syntheticIndex()
	t.Logf("TIMING index of 200,000 entries built in %d ms", time.Since(startedBuilding).Milliseconds())
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("MEMORY ~%.1f MB heap for 200,000 entries", float64(after.HeapAlloc-before.HeapAlloc)/(1<<20))
	slices := index.allSlicesForTest()

	for _, testCase := range []struct {
		label   string
		request SearchRequest
	}{
		{"common 'event' (20,000 matches)", SearchRequest{Query: "event"}},
		{"rare 'unique_marker'", SearchRequest{Query: "unique_marker"}},
		{"1 char 'e' (most match)", SearchRequest{Query: "e"}},
		{"no match 'zzzz'", SearchRequest{Query: "zzzz"}},
		{"db.name 'bigdb_042.orders'", SearchRequest{Query: "bigdb_042.orders"}},
		{"'event' limit 1000", SearchRequest{Query: "event", Limit: 1000}},
	} {
		var best time.Duration
		var count int
		for attempt := range 5 {
			startedAt := time.Now()
			result := searchSlices(slices, testCase.request)
			elapsed := time.Since(startedAt)
			if attempt == 0 || elapsed < best {
				best = elapsed
			}
			count = len(result.Results)
		}
		t.Logf("TIMING search %-34s %4d µs (best of 5, %d results)", testCase.label, best.Microseconds(), count)
		if best > 50*time.Millisecond {
			t.Errorf("%s took %v, target < 50 ms", testCase.label, best)
		}
	}
	if result := searchSlices(slices, SearchRequest{Query: "unique_marker"}); len(result.Results) != 1 || result.Results[0].Database != "bigdb_137" {
		t.Errorf("rare search: %+v", result)
	}
}

// TestFuzzyMultiWordSearch reproduces the reported case: a shorthand word,
// then the rest of the name, with an unrelated word of the name in between.
func TestFuzzyMultiWordSearch(t *testing.T) {
	index := newNameIndex()
	index.publish(index.buildSlice("shop", time.Now(), []IndexEntry{
		{Database: "shop", Kind: ObjectTable, Name: "instamart_ad_campaign_details"},
		{Database: "shop", Kind: ObjectTable, Name: "campaign_instant_details"}, // words present but out of order
		{Database: "shop", Kind: ObjectTable, Name: "orders"},
	}))
	slices := index.allSlicesForTest()
	result := searchSlices(slices, SearchRequest{Query: "insta campaign_details"})
	if len(result.Results) != 1 || result.Results[0].Name != "instamart_ad_campaign_details" {
		t.Errorf("fuzzy shorthand: %+v", result.Results)
	}
}

// allSlicesForTest returns every published slice (the latency test searches all of them).
func (index *nameIndex) allSlicesForTest() []*indexSlice {
	index.mutex.RLock()
	defer index.mutex.RUnlock()
	all := make([]*indexSlice, 0, len(index.slices))
	for _, slice := range index.slices {
		all = append(all, slice)
	}
	return all
}
