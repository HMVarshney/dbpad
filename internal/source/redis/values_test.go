package redissource

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"dbpad/internal/core"
)

func columnNames(page core.ValuePage) []string {
	names := make([]string, len(page.Columns))
	for index, column := range page.Columns {
		names[index] = column.Name
	}
	return names
}

func TestValuePageString(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()
	server.Set("text", "héllo")
	page, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Type != "string" || page.Truncated || page.Next != "" || !reflect.DeepEqual(columnNames(page), []string{"value"}) ||
		!reflect.DeepEqual(page.Rows, [][]any{{"héllo"}}) {
		t.Fatalf("%+v", page)
	}

	server.Set("binary", "\xff\xfe")
	page, _ = source.ValuePage(ctx, core.ValuePageRequest{Key: "binary"})
	if !reflect.DeepEqual(page.Rows, [][]any{{`\xfffe`}}) {
		t.Errorf("invalid UTF-8 must be hex: %+v", page.Rows)
	}

	server.Set("empty", "")
	page, err = source.ValuePage(ctx, core.ValuePageRequest{Key: "empty"})
	if err != nil || !reflect.DeepEqual(page.Rows, [][]any{{""}}) {
		t.Errorf("empty string: %+v, %v", page, err)
	}
	if _, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "missing"}); !errors.Is(err, core.ErrKeyNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestValuePageStringTruncatesAtOneMiB(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()

	server.Set("exact", strings.Repeat("a", 1<<20))
	page, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "exact"})
	if err != nil || page.Truncated || len(page.Rows[0][0].(string)) != 1<<20 {
		t.Fatalf("exactly 1 MiB is returned whole: truncated=%v, %v", page.Truncated, err)
	}

	server.Set("big", strings.Repeat("a", 1<<20+10))
	page, err = source.ValuePage(ctx, core.ValuePageRequest{Key: "big"})
	if err != nil {
		t.Fatal(err)
	}
	if !page.Truncated || len(page.Rows[0][0].(string)) != 1<<20 {
		t.Fatalf("truncated=%v, length=%d", page.Truncated, len(page.Rows[0][0].(string)))
	}

	// a multi-byte character cut by the limit is dropped instead of turning the whole text into hex
	server.Set("euros", strings.Repeat("a", 1<<20-1)+strings.Repeat("€", 100))
	page, _ = source.ValuePage(ctx, core.ValuePageRequest{Key: "euros"})
	text := page.Rows[0][0].(string)
	if !page.Truncated || strings.HasPrefix(text, `\x`) || len(text) != 1<<20-1 {
		t.Fatalf("cut multi-byte text: truncated=%v, prefix=%q, length=%d", page.Truncated, text[:4], len(text))
	}
}

func TestValuePageHashPagesWithCursor(t *testing.T) {
	source, server := newTestSource(t)
	for number := 0; number < 25; number++ {
		server.HSet("profile", fmt.Sprintf("field%02d", number), fmt.Sprintf("value%02d", number))
	}
	hookChunker(source, 10)
	cursor := ""
	var rows [][]any
	pages := 0
	for {
		page, err := source.ValuePage(context.Background(), core.ValuePageRequest{Key: "profile", Cursor: cursor, Count: 10})
		if err != nil {
			t.Fatal(err)
		}
		if page.Type != "hash" || !reflect.DeepEqual(columnNames(page), []string{"field", "value"}) {
			t.Fatalf("%+v", page)
		}
		rows = append(rows, page.Rows...)
		pages++
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if len(rows) != 25 || pages != 3 {
		t.Fatalf("%d rows in %d pages", len(rows), pages)
	}
	seenFields := map[any]any{}
	for _, row := range rows {
		seenFields[row[0]] = row[1]
	}
	if len(seenFields) != 25 || seenFields["field07"] != "value07" {
		t.Fatalf("fields: %v", seenFields)
	}
}

func TestValuePageHashMatch(t *testing.T) {
	source, server := newTestSource(t)
	server.HSet("profile", "name", "Rahul")
	server.HSet("profile", "nickname", "R")
	server.HSet("profile", "email", "r@example.com")
	page, err := source.ValuePage(context.Background(), core.ValuePageRequest{Key: "profile", Match: "n*"})
	if err != nil || len(page.Rows) != 2 {
		t.Fatalf("%+v, %v", page, err)
	}
}

func TestValuePageSetPagesWithCursor(t *testing.T) {
	source, server := newTestSource(t)
	for number := 0; number < 12; number++ {
		server.SAdd("tags", fmt.Sprintf("tag%02d", number))
	}
	hookChunker(source, 5)
	first, err := source.ValuePage(context.Background(), core.ValuePageRequest{Key: "tags", Count: 5})
	if err != nil || first.Type != "set" || len(first.Rows) != 5 || first.Next != "5" || !reflect.DeepEqual(columnNames(first), []string{"member"}) {
		t.Fatalf("%+v, %v", first, err)
	}
	last, err := source.ValuePage(context.Background(), core.ValuePageRequest{Key: "tags", Count: 5, Cursor: "10"})
	if err != nil || len(last.Rows) != 2 || last.Next != "" {
		t.Fatalf("%+v, %v", last, err)
	}
}

func TestValuePageListByOffset(t *testing.T) {
	source, server := newTestSource(t)
	for number := 0; number < 12; number++ {
		server.RPush("queue", fmt.Sprintf("item%02d", number))
	}
	ctx := context.Background()
	first, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "queue", Count: 5})
	if err != nil || first.Type != "list" || !reflect.DeepEqual(columnNames(first), []string{"index", "value"}) {
		t.Fatalf("%+v, %v", first, err)
	}
	if len(first.Rows) != 5 || first.Rows[0][0] != int64(0) || first.Rows[0][1] != "item00" || first.Next != "5" {
		t.Fatalf("first page: %+v next=%q", first.Rows, first.Next)
	}
	second, _ := source.ValuePage(ctx, core.ValuePageRequest{Key: "queue", Count: 5, Cursor: first.Next})
	if second.Rows[0][0] != int64(5) || second.Rows[0][1] != "item05" || second.Next != "10" {
		t.Fatalf("second page: %+v next=%q", second.Rows, second.Next)
	}
	third, _ := source.ValuePage(ctx, core.ValuePageRequest{Key: "queue", Count: 5, Cursor: second.Next})
	if len(third.Rows) != 2 || third.Next != "" {
		t.Fatalf("last page: %+v next=%q", third.Rows, third.Next)
	}
	exactly, _ := source.ValuePage(ctx, core.ValuePageRequest{Key: "queue", Count: 6, Cursor: "6"})
	if len(exactly.Rows) != 6 || exactly.Next != "" {
		t.Fatalf("a page that ends at the list's end has no next: %+v", exactly)
	}
	if _, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "queue", Cursor: "-3"}); !errors.Is(err, core.ErrInvalidKeyValueRequest) {
		t.Errorf("negative offset: %v", err)
	}
}

func TestValuePageSortedSetByRank(t *testing.T) {
	source, server := newTestSource(t)
	for number := 0; number < 7; number++ {
		server.ZAdd("board", float64(number)+0.5, fmt.Sprintf("player%d", number))
	}
	ctx := context.Background()
	first, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "board", Count: 4, Match: "ignored*"})
	if err != nil || first.Type != "zset" || !reflect.DeepEqual(columnNames(first), []string{"member", "score"}) {
		t.Fatalf("%+v, %v", first, err)
	}
	want := [][]any{{"player0", 0.5}, {"player1", 1.5}, {"player2", 2.5}, {"player3", 3.5}}
	if !reflect.DeepEqual(first.Rows, want) || first.Next != "4" {
		t.Fatalf("rows %+v next=%q (match is ignored for sorted sets)", first.Rows, first.Next)
	}
	second, _ := source.ValuePage(ctx, core.ValuePageRequest{Key: "board", Count: 4, Cursor: "4"})
	if len(second.Rows) != 3 || second.Next != "" {
		t.Fatalf("%+v", second)
	}
}

func TestValuePageStreamNewestFirstWithFieldColumns(t *testing.T) {
	source, server := newTestSource(t)
	for number := 1; number <= 5; number++ {
		fields := []string{"kind", fmt.Sprintf("k%d", number)}
		if number == 3 {
			fields = []string{"extra", "only-in-3", "kind", "k3"}
		}
		server.XAdd("events", fmt.Sprintf("%d-0", number), fields)
	}
	ctx := context.Background()
	first, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "events", Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	if first.Type != "stream" || !reflect.DeepEqual(columnNames(first), []string{"id", "kind", "extra"}) {
		t.Fatalf("columns: %v (first-seen order of the page)", columnNames(first))
	}
	wantFirst := [][]any{{"5-0", "k5", nil}, {"4-0", "k4", nil}, {"3-0", "k3", "only-in-3"}}
	if !reflect.DeepEqual(first.Rows, wantFirst) || first.Next != "3-0" {
		t.Fatalf("rows %+v next=%q", first.Rows, first.Next)
	}
	second, err := source.ValuePage(ctx, core.ValuePageRequest{Key: "events", Count: 3, Cursor: first.Next})
	if err != nil {
		t.Fatal(err)
	}
	wantSecond := [][]any{{"2-0", "k2"}, {"1-0", "k1"}}
	if !reflect.DeepEqual(second.Rows, wantSecond) || second.Next != "" || !reflect.DeepEqual(columnNames(second), []string{"id", "kind"}) {
		t.Fatalf("rows %+v next=%q columns %v", second.Rows, second.Next, columnNames(second))
	}
}

func TestValuePageUnknownTypePassesThrough(t *testing.T) {
	source, server := newTestSource(t)
	server.Set("doc", "x")
	source.redisClient.AddHook(typeOverride("ReJSON-RL"))
	page, err := source.ValuePage(context.Background(), core.ValuePageRequest{Key: "doc"})
	if err != nil || page.Type != "ReJSON-RL" || page.Columns == nil || len(page.Columns) != 0 || page.Rows == nil || len(page.Rows) != 0 {
		t.Fatalf("%+v, %v", page, err)
	}
}
