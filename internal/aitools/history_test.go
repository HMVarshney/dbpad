package aitools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"dbpad/internal/store"
)

const historyProfiles = `profiles:
  - {id: orders, name: Orders, kind: postgres, host: 127.0.0.1, database: main, user: owner}
  - {id: closed, name: Closed, kind: postgres, host: 127.0.0.1, database: main, user: owner}
  - {id: live, name: Live, kind: postgres, host: 127.0.0.1, database: main, user: owner, prod: true}
`

func (current fixture) record(t *testing.T, entry store.HistoryEntry) {
	t.Helper()
	if entry.StartedAt.IsZero() {
		entry.StartedAt = time.Now()
	}
	if _, err := current.history.AddHistory(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
}

func statementsOf(result QueryResult) []string {
	statements := []string{}
	for _, row := range result.Rows {
		statements = append(statements, row[3].(string))
	}
	return statements
}

func TestHistoryShowsOnlyOpenedConnections(t *testing.T) {
	current := newFixture(t, historyProfiles, nil)
	for _, profileID := range []string{"orders", "closed", "live", "deleted"} {
		current.record(t, store.HistoryEntry{ProfileID: profileID, Statement: "select '" + profileID + "'"})
	}
	expect := func(input HistoryInput, wantStatements ...string) {
		t.Helper()
		result, err := current.service.History(context.Background(), input)
		if err != nil || !slices.Equal(statementsOf(result), append([]string{}, wantStatements...)) {
			t.Fatalf("%+v: got %v %v, want %v", input, statementsOf(result), err, wantStatements)
		}
	}
	expect(HistoryInput{})
	current.allow(t, "orders", true)
	current.allow(t, "live", true) // production without a read-only user stays shut
	expect(HistoryInput{}, "select 'orders'")
	expect(HistoryInput{Connection: "ORDERS"}, "select 'orders'")
	if _, err := current.service.History(context.Background(), HistoryInput{Connection: "Closed"}); !errors.Is(err, ErrAccessOff) {
		t.Fatalf("closed connection: %v", err)
	}
	if _, err := current.service.History(context.Background(), HistoryInput{Connection: "Live"}); !errors.Is(err, errNeedsReadOnlyUser) {
		t.Fatalf("production without a read-only user: %v", err)
	}
	current.allow(t, "orders", false)
	expect(HistoryInput{})
	if recorded := len(current.entries(t)); recorded != 4 {
		t.Fatalf("searching the history added to it: %d runs", recorded)
	}
}

func TestHistoryFiltersAndPages(t *testing.T) {
	current := newFixture(t, historyProfiles, nil)
	current.allow(t, "orders", true)
	current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: "select old from Brands", StartedAt: time.Now().AddDate(0, 0, -3)})
	current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: "select broken", ErrorMessage: "no such column"})
	current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: "select by_ai", Origin: store.OriginAI})
	for _, testCase := range []struct {
		input HistoryInput
		want  []string
	}{
		{HistoryInput{Search: "brands"}, []string{"select old from Brands"}},
		{HistoryInput{OnlyFailed: true}, []string{"select broken"}},
		{HistoryInput{RanBy: "ai"}, []string{"select by_ai"}},
		{HistoryInput{RanBy: "user"}, []string{"select broken", "select old from Brands"}},
		{HistoryInput{Since: time.Now().AddDate(0, 0, -1).Format(time.DateOnly)}, []string{"select by_ai", "select broken"}},
		{HistoryInput{Since: time.Now().AddDate(0, 0, -4).Format(time.RFC3339), MaxRows: 1}, []string{"select by_ai"}},
	} {
		result, err := current.service.History(context.Background(), testCase.input)
		if err != nil || !slices.Equal(statementsOf(result), testCase.want) {
			t.Errorf("%+v: got %v %v, want %v", testCase.input, statementsOf(result), err, testCase.want)
		}
	}
	for _, input := range []HistoryInput{{Since: "yesterday"}, {RanBy: "me"}, {Cursor: "x"}} {
		if _, err := current.service.History(context.Background(), input); err == nil {
			t.Errorf("%+v was accepted", input)
		}
	}

	// long statements: an answer is cut by size, and the pages together still show every run once
	for index := range 300 {
		current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: fmt.Sprintf("select %d /* %s */", index, strings.Repeat("x", 1900))})
	}
	seen := map[string]bool{}
	input := HistoryInput{MaxRows: 200}
	for range 20 {
		result, err := current.service.History(context.Background(), input)
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range statementsOf(result) {
			if seen[statement] {
				t.Fatalf("twice: %.20s", statement)
			}
			seen[statement] = true
		}
		if input.Cursor = result.Next; input.Cursor == "" {
			break
		}
	}
	if len(seen) != 303 || input.Cursor != "" {
		t.Fatalf("%d runs over all pages, cursor %q", len(seen), input.Cursor)
	}
}

func TestHistoryLeavesOutSecrets(t *testing.T) {
	current := newFixture(t, historyProfiles, nil)
	current.allow(t, "orders", true)
	for _, statement := range []string{
		"create user reader PASSWORD 'hunter2'", "alter user reader identified with sha256_password by 'hunter2'", "AUTH hunter2", "config set requirepass hunter2",
		"acl setuser reader on >hunter2", "select * from s3('https://example.com/x', 'KEYID', 'hunter2')", "select * from `mysql`('db:3306', 'main', 'orders', 'root', 'hunter2')",
		"select * from remoteSecure ('db', main.orders, 'root', 'hunter2')", "create secret example (type s3)", "select dblink_connect('postgres://root:hunter2@db/main')",
		"copy orders from 's3://x' credentials 'hunter2'", "insert into clients (api_key) values ('hunter2')", "select pgp_sym_decrypt(note, 'hunter2') from orders",
	} {
		current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: statement})
	}
	current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: "select 1", ErrorMessage: "cannot reach postgres://root:hunter2@db/main"})
	current.record(t, store.HistoryEntry{ProfileID: "orders", Statement: "select author, count(*) from orders group by author"})
	result, err := current.service.History(context.Background(), HistoryInput{})
	if err != nil || !slices.Equal(statementsOf(result), []string{"select author, count(*) from orders group by author"}) {
		t.Fatalf("%v %v", statementsOf(result), err)
	}
}
