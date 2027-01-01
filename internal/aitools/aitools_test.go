package aitools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
	"dbpad/internal/profiles"
	"dbpad/internal/settings"
	"dbpad/internal/source/ch"
	"dbpad/internal/source/pg"
	"dbpad/internal/store"
)

type passwordMap map[string]string

func (passwords passwordMap) Password(secretID string) (string, error) {
	return passwords[secretID], nil
}

type fixture struct {
	service      *Service
	settings     *settings.Store
	history      *store.Store
	profilesPath string
	passwords    passwordMap
}

func (current fixture) writeProfiles(t *testing.T, yamlText string) {
	t.Helper()
	if err := os.WriteFile(current.profilesPath, []byte(yamlText), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T, yamlText string, openers map[core.Kind]core.Opener) fixture {
	t.Helper()
	directory := t.TempDir()
	created := fixture{profilesPath: filepath.Join(directory, "profiles.yaml"), settings: settings.NewStore(filepath.Join(directory, "settings.yaml")), passwords: passwordMap{}}
	created.writeProfiles(t, yamlText)
	registry, err := profiles.NewRegistry("", created.profilesPath)
	if err != nil {
		t.Fatal(err)
	}
	if created.history, err = store.Open(filepath.Join(directory, "dbpad.db")); err != nil {
		t.Fatal(err)
	}
	created.service = New(Config{Registry: registry, Settings: created.settings, Passwords: created.passwords, History: created.history, Openers: openers})
	t.Cleanup(func() { created.service.Close(); _ = created.history.Close() })
	return created
}

func (current fixture) allow(t *testing.T, profileID string, allowed bool) {
	t.Helper()
	if err := current.settings.SetAIAccess(profileID, allowed); err != nil {
		t.Fatal(err)
	}
}

func (current fixture) entries(t *testing.T) []store.HistoryEntry {
	t.Helper()
	entries, err := current.history.SearchHistory(context.Background(), "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

const exampleProfile = "profiles:\n  - {id: example, name: Example, kind: postgres, host: 127.0.0.1, database: main, user: owner%s}\n"

func TestAccessIsOptInAndLive(t *testing.T) {
	type opening struct {
		user, password string
		readOnly       bool
	}
	var openings []opening
	errNoServer := errors.New("no server")
	opener := func(_ context.Context, profile core.Profile, password string, _ string) (core.Source, error) {
		openings = append(openings, opening{profile.User, password, profile.ReadOnly})
		return nil, errNoServer
	}
	current := newFixture(t, fmt.Sprintf(exampleProfile, ""), map[core.Kind]core.Opener{core.KindPostgres: opener})
	current.passwords["example"] = "owner-secret"
	current.passwords[core.ReadOnlyUserSecretID("example")] = "reader-secret"
	runQuery := func() error {
		_, err := current.service.Query(context.Background(), QueryInput{Connection: "Example", SQL: "select 1"})
		return err
	}

	if list, err := current.service.Connections(context.Background()); err != nil || len(list.Connections) != 0 {
		t.Fatalf("connections before opting in: %+v %v", list, err)
	}
	if err := runQuery(); !errors.Is(err, ErrAccessOff) || len(openings) != 0 {
		t.Fatalf("before opting in: %v, openings %v", err, openings)
	}
	current.allow(t, "example", true)
	if err := runQuery(); !errors.Is(err, errNoServer) {
		t.Fatalf("after opting in: %v", err)
	}
	current.writeProfiles(t, fmt.Sprintf(exampleProfile, ", read_only_user: reader"))
	if err := runQuery(); !errors.Is(err, errNoServer) {
		t.Fatalf("with a read-only user: %v", err)
	}
	want := []opening{{"owner", "owner-secret", true}, {"reader", "reader-secret", true}}
	if len(openings) != 2 || openings[0] != want[0] || openings[1] != want[1] {
		t.Fatalf("opened as %+v, want %+v", openings, want)
	}

	current.writeProfiles(t, fmt.Sprintf(exampleProfile, ", prod: true"))
	if err := runQuery(); err == nil || !strings.Contains(err.Error(), "needs a read-only user") {
		t.Fatalf("prod without a read-only user: %v", err)
	}
	current.allow(t, "example", false)
	if err := runQuery(); !errors.Is(err, ErrAccessOff) {
		t.Fatalf("after turning off: %v", err)
	}
	if err := os.WriteFile(current.profilesPath, []byte("profiles: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runQuery(); err == nil || len(openings) != 2 {
		t.Fatalf("unreadable profiles: %v, openings %v", err, openings)
	}
	entries := current.entries(t)
	if len(entries) != 6 {
		t.Fatalf("%d history entries, want 6", len(entries))
	}
	for _, entry := range entries {
		if entry.Origin != store.OriginAI || entry.ErrorMessage == "" {
			t.Errorf("entry %+v", entry)
		}
	}
}

func TestResultIsCut(t *testing.T) {
	sink := &limitedSink{rows: [][]any{}, maxResultBytes: defaultMaxResultBytes}
	longText := strings.Repeat("é", maxCellBytes)
	if err := sink.Rows([][]any{{longText, []any{longText}, 1, nil}}); err != nil {
		t.Fatal(err)
	}
	for _, cell := range sink.rows[0][:2] {
		if text, isText := cell.(string); !isText || len(text) > maxCellBytes+60 || !strings.Contains(text, "cut") {
			t.Errorf("cell not cut: %T %.40v", cell, cell)
		}
	}
	for range 200 {
		if err := sink.Rows([][]any{{longText}}); err != nil {
			t.Fatal(err)
		}
	}
	if sink.resultBytes > sink.maxResultBytes || !sink.full || !strings.Contains(sink.incomplete(false, 10), "only the first") {
		t.Fatalf("bytes %d, full %v, %q", sink.resultBytes, sink.full, sink.incomplete(false, 10))
	}
}

// runStatement uses the owner's own connection, outside aitools.
func runStatement(t *testing.T, opener core.Opener, profile core.Profile, statement string) *coretest.CollectingSink {
	t.Helper()
	sink := &coretest.CollectingSink{}
	session := coretest.MustOpenSession(t, opener, profile)
	if _, err := session.Query(context.Background(), core.QueryRequest{QueryID: coretest.NextQueryID(t), SQL: statement, RowCap: 10}, sink); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return sink
}

func TestPostgresAsReadOnlyUser(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	owner := core.Profile{ID: "owner", Name: "owner", Kind: core.KindPostgres, Host: "127.0.0.1", Port: port, Database: "postgres", User: "dbpad"}
	for _, statement := range []string{
		"do $$ begin if not exists (select 1 from pg_roles where rolname = 'ai_reader') then create role ai_reader login; end if; end $$",
		"drop table if exists ai_orders", "create table ai_orders (order_id int primary key, note text)", "insert into ai_orders values (1, 'first')",
		"grant select on ai_orders to ai_reader",
	} {
		runStatement(t, pg.Open, owner, statement)
	}
	current := newFixture(t, fmt.Sprintf("profiles:\n  - {id: shop, name: Shop, kind: postgres, host: 127.0.0.1, port: %d, database: postgres, user: dbpad, read_only_user: ai_reader, prod: true}\n", port),
		map[core.Kind]core.Opener{core.KindPostgres: pg.Open})
	current.allow(t, "shop", true)
	ctx := context.Background()

	result, err := current.service.Query(ctx, QueryInput{Connection: "shop", SQL: "select current_user::text, note from ai_orders"})
	if err != nil || len(result.Rows) != 1 || result.Rows[0][0] != "ai_reader" || result.Rows[0][1] != "first" || result.Incomplete != "" {
		t.Fatalf("query: %+v %v", result, err)
	}
	if _, err := current.service.Query(ctx, QueryInput{Connection: "shop", SQL: "delete from ai_orders"}); !errors.Is(err, core.ErrGuardRefused) {
		t.Fatalf("delete: %v", err)
	}
	if result, err := current.service.Query(ctx, QueryInput{Connection: "shop", SQL: "select generate_series(1, 5000)", MaxRows: 50000}); err != nil || len(result.Rows) != maxRows || result.Incomplete == "" {
		t.Fatalf("row cap: %d rows, %q, %v", len(result.Rows), result.Incomplete, err)
	}
	plan, err := current.service.Explain(ctx, QueryInput{Connection: "shop", SQL: "select * from ai_orders"})
	if err != nil || !strings.Contains(fmt.Sprint(plan.Rows), "Scan") {
		t.Fatalf("explain: %+v %v", plan, err)
	}
	if _, err := current.service.Explain(ctx, QueryInput{Connection: "shop", SQL: "analyze delete from ai_orders"}); !errors.Is(err, core.ErrGuardRefused) {
		t.Fatalf("explain analyze: %v", err)
	}
	if schemas, err := current.service.Tables(ctx, TablesInput{Connection: "shop"}); err != nil || !strings.Contains(fmt.Sprint(schemas.Schemas), "public") {
		t.Fatalf("schemas: %+v %v", schemas, err)
	}
	if tables, err := current.service.Tables(ctx, TablesInput{Connection: "shop", Schema: "public", Search: "AI_ord"}); err != nil || len(tables.Tables) != 1 {
		t.Fatalf("tables: %+v %v", tables, err)
	}
	if description, err := current.service.DescribeTable(ctx, TableInput{Connection: "shop", Table: "ai_orders"}); err != nil || len(description.Columns) != 2 {
		t.Fatalf("describe: %+v %v", description, err)
	}

	// giving up stops the statement on the server
	cancelCtx, giveUp := context.WithTimeout(ctx, 500*time.Millisecond)
	defer giveUp()
	startedAt := time.Now()
	if _, err := current.service.Query(cancelCtx, QueryInput{Connection: "shop", SQL: "select pg_sleep(20) /* ai_cancel_probe */"}); err == nil {
		t.Fatal("cancelled statement finished")
	}
	if elapsed := time.Since(startedAt); elapsed > 5*time.Second {
		t.Fatalf("cancelled after %s", elapsed)
	}
	stillRunning := runStatement(t, pg.Open, owner, "select count(*) from pg_stat_activity where state = 'active' and usename = 'ai_reader'")
	if stillRunning.ReceivedRows[0][0] != int64(0) {
		t.Fatal("the statement still runs on the server")
	}
	if remaining := runStatement(t, pg.Open, owner, "select count(*) from ai_orders"); remaining.ReceivedRows[0][0] != int64(1) {
		t.Fatalf("rows left: %v", remaining.ReceivedRows)
	}
}

func TestClickHouse(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_CH_HTTP_PORT")
	owner := core.Profile{ID: "owner", Name: "owner", Kind: core.KindClickHouse, Host: "127.0.0.1", Port: port, Database: "default", User: "default"}
	runStatement(t, ch.Open, owner, "create table if not exists ai_events (event_id UInt64) engine = MergeTree order by event_id")
	runStatement(t, ch.Open, owner, "insert into ai_events values (1)")
	current := newFixture(t, fmt.Sprintf("profiles:\n  - {id: events, name: Events, kind: clickhouse, host: 127.0.0.1, port: %d, database: default, user: default}\n", port),
		map[core.Kind]core.Opener{core.KindClickHouse: ch.Open})
	current.allow(t, "events", true)
	ctx := context.Background()
	if result, err := current.service.Query(ctx, QueryInput{Connection: "events", SQL: "select number from numbers(3);"}); err != nil || len(result.Rows) != 3 {
		t.Fatalf("query: %+v %v", result, err)
	}
	for _, statement := range []string{"truncate table ai_events", "select * from url('http://127.0.0.1:1', 'TSV', 'a String')", "select 1 settings max_rows_to_read = 0"} {
		if _, err := current.service.Query(ctx, QueryInput{Connection: "events", SQL: statement}); !errors.Is(err, core.ErrGuardRefused) {
			t.Errorf("%s: %v", statement, err)
		}
	}
	if _, err := current.service.Query(ctx, QueryInput{Connection: "events", SQL: "select count() from numbers(150000000)"}); err == nil {
		t.Error("a 150 million row read ran")
	}
	if plan, err := current.service.Explain(ctx, QueryInput{Connection: "events", SQL: "select * from ai_events where event_id = 1;"}); err != nil || !strings.Contains(fmt.Sprint(plan.Rows), "PrimaryKey") {
		t.Fatalf("explain: %+v %v", plan, err)
	}
	if tables, err := current.service.Tables(ctx, TablesInput{Connection: "events", Search: "ai_ev"}); err != nil || len(tables.Tables) != 1 {
		t.Fatalf("tables: %+v %v", tables, err)
	}
	if description, err := current.service.DescribeTable(ctx, TableInput{Connection: "events", Table: "ai_events"}); err != nil || len(description.Columns) != 1 {
		t.Fatalf("describe: %+v %v", description, err)
	}
}
