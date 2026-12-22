package redissource

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

func profileFor(t *testing.T, server *miniredis.Miniredis) core.Profile {
	t.Helper()
	port, err := strconv.Atoi(server.Port())
	if err != nil {
		t.Fatal(err)
	}
	return core.Profile{ID: "redis-test", Name: "Cache", Kind: core.KindRedis, Host: server.Host(), Port: port}
}

func openSource(t *testing.T, server *miniredis.Miniredis, mutate func(*core.Profile)) *Source {
	t.Helper()
	profile := profileFor(t, server)
	if mutate != nil {
		mutate(&profile)
	}
	openedSource, err := Open(context.Background(), profile, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = openedSource.Close() })
	return openedSource.(*Source)
}

func newTestSource(t *testing.T) (*Source, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	return openSource(t, server, nil), server
}

// scanChunker is a go-redis hook that makes SCAN, HSCAN and SSCAN return at most chunkSize items per call
// (miniredis ignores COUNT and always returns everything), so cursor continuation is exercised. It also
// records every command name sent, to prove KEYS is never used.
type scanChunker struct {
	chunkSize int
	mutex     sync.Mutex
	scanCalls []string // "SCAN <cursor> <match>" per call
	commands  []string
}

func (chunker *scanChunker) DialHook(next redis.DialHook) redis.DialHook { return next }

func (chunker *scanChunker) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, commands []redis.Cmder) error {
		chunker.mutex.Lock()
		for _, command := range commands {
			chunker.commands = append(chunker.commands, strings.ToUpper(command.Name()))
		}
		chunker.mutex.Unlock()
		return next(ctx, commands)
	}
}

func (chunker *scanChunker) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, command redis.Cmder) error {
		name := strings.ToUpper(command.Name())
		chunker.mutex.Lock()
		chunker.commands = append(chunker.commands, name)
		chunker.mutex.Unlock()
		scanCommand, isScan := command.(*redis.ScanCmd)
		if !isScan || chunker.chunkSize == 0 {
			return next(ctx, command)
		}
		commandArguments := command.Args()
		// SCAN cursor [MATCH m] [COUNT n]; HSCAN/SSCAN key cursor ...
		cursorPosition, itemWidth := 1, 1
		if name != "SCAN" {
			cursorPosition = 2
		}
		if name == "HSCAN" {
			itemWidth = 2
		}
		cursor, _ := strconv.Atoi(fmt.Sprint(commandArguments[cursorPosition]))
		chunker.mutex.Lock()
		chunker.scanCalls = append(chunker.scanCalls, fmt.Sprint(commandArguments[:min(len(commandArguments), cursorPosition+3)]...))
		chunker.mutex.Unlock()
		fullArguments := append([]any{}, commandArguments...)
		fullArguments[cursorPosition] = 0
		for position := 0; position+1 < len(fullArguments); position++ {
			if strings.EqualFold(fmt.Sprint(fullArguments[position]), "count") {
				fullArguments[position+1] = 1_000_000 // some miniredis scans honor COUNT; this hook does the paging
			}
		}
		fullCommand := redis.NewScanCmd(ctx, nil, fullArguments...)
		if err := next(ctx, fullCommand); err != nil {
			return err
		}
		allItems, _ := fullCommand.Val()
		start := min(cursor*itemWidth, len(allItems))
		end := min(start+chunker.chunkSize*itemWidth, len(allItems))
		nextCursor := uint64(0)
		if end < len(allItems) {
			nextCursor = uint64(end / itemWidth)
		}
		scanCommand.SetVal(allItems[start:end], nextCursor)
		return nil
	}
}

func hookChunker(source *Source, chunkSize int) *scanChunker {
	chunker := &scanChunker{chunkSize: chunkSize}
	source.redisClient.AddHook(chunker)
	return chunker
}

func TestOpenValidatesDatabaseAndAuthenticates(t *testing.T) {
	server := miniredis.RunT(t)
	profile := profileFor(t, server)

	if _, err := Open(context.Background(), profile, "", "abc"); err == nil {
		t.Error("a non-numeric database override must be refused")
	}
	badProfile := profile
	badProfile.Database = "x"
	if _, err := Open(context.Background(), badProfile, "", ""); err == nil {
		t.Error("a non-numeric profile database must be refused")
	}

	server.RequireUserAuth("alice", "s3cret-pass")
	aliceProfile := profile
	aliceProfile.User = "alice"
	openedSource, err := Open(context.Background(), aliceProfile, "s3cret-pass", "")
	if err != nil {
		t.Fatalf("ACL user with the right password: %v", err)
	}
	_ = openedSource.Close()
	_, err = Open(context.Background(), aliceProfile, "wrong-pass-123", "")
	if err == nil {
		t.Fatal("a wrong password must fail")
	}
	if strings.Contains(err.Error(), "wrong-pass-123") || strings.Contains(err.Error(), "s3cret-pass") {
		t.Errorf("the error leaks a password: %v", err)
	}
}

func TestOpenUsesTheDatabaseOverride(t *testing.T) {
	server := miniredis.RunT(t)
	server.DB(3).Set("only-in-3", "x")
	server.Set("only-in-0", "y")
	profile := profileFor(t, server)

	overridden, err := Open(context.Background(), profile, "", "3")
	if err != nil {
		t.Fatal(err)
	}
	defer overridden.Close()
	page, err := overridden.(*Source).ScanKeys(context.Background(), core.KeyScanRequest{})
	if err != nil || len(page.Keys) != 1 || page.Keys[0].Key != "only-in-3" {
		t.Fatalf("override database 3: %+v, %v", page, err)
	}

	profile.Database = "3"
	fromProfile, err := Open(context.Background(), profile, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer fromProfile.Close()
	page, _ = fromProfile.(*Source).ScanKeys(context.Background(), core.KeyScanRequest{})
	if len(page.Keys) != 1 || page.Keys[0].Key != "only-in-3" {
		t.Fatalf("profile database 3: %+v", page)
	}
	if fromProfile.Kind() != core.KindRedis || !reflect.DeepEqual(fromProfile.Capabilities(), []core.Capability{core.CapabilityKeyValue}) {
		t.Error("kind and capabilities")
	}
}

func TestDatabasesDegradesWithoutInfoAndConfig(t *testing.T) {
	source, server := newTestSource(t)
	// miniredis answers INFO keyspace and CONFIG GET with errors: the count falls back to 16 and only the current
	// database is listed, sized with DBSIZE.
	empty, err := source.Databases(context.Background())
	if err != nil || empty.Count != 16 || len(empty.Databases) != 0 {
		t.Fatalf("empty server: %+v, %v", empty, err)
	}
	server.Set("a", "1")
	server.Set("b", "2")
	databases, err := source.Databases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if databases.Count != 16 || !reflect.DeepEqual(databases.Databases, []core.KeyValueDatabase{{Index: 0, Keys: 2}}) {
		t.Fatalf("got %+v", databases)
	}
}

func TestScanKeysPagingMatchAndContinuation(t *testing.T) {
	source, server := newTestSource(t)
	for number := 0; number < 25; number++ {
		server.Set(fmt.Sprintf("user:%02d", number), "x")
	}
	for number := 0; number < 5; number++ {
		server.Set(fmt.Sprintf("order:%d", number), "x")
	}
	server.SetTTL("user:03", 90*time.Second)
	chunker := hookChunker(source, 10)
	ctx := context.Background()

	// count 10 with 10-key chunks: one SCAN call is enough per page; continue with the returned cursor
	seen := map[string]core.KeyInfo{}
	cursor := ""
	pages := 0
	for {
		page, err := source.ScanKeys(ctx, core.KeyScanRequest{Match: "user:*", Cursor: cursor, Count: 10})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, keyInfo := range page.Keys {
			if _, duplicate := seen[keyInfo.Key]; duplicate {
				t.Fatalf("%s returned twice", keyInfo.Key)
			}
			seen[keyInfo.Key] = keyInfo
		}
		if page.Done {
			if page.Cursor != "0" {
				t.Fatalf("done with cursor %q", page.Cursor)
			}
			break
		}
		if page.Cursor == "0" || page.Cursor == cursor {
			t.Fatalf("cursor did not advance: %q", page.Cursor)
		}
		cursor = page.Cursor
	}
	if len(seen) != 25 || pages != 3 {
		t.Fatalf("got %d keys in %d pages, want 25 in 3", len(seen), pages)
	}
	if seen["user:00"].Type != "string" || seen["user:00"].TTLMs != -1 {
		t.Errorf("type/ttl of a plain key: %+v", seen["user:00"])
	}
	if ttl := seen["user:03"].TTLMs; ttl < 80_000 || ttl > 90_000 {
		t.Errorf("ttlMs of an expiring key: %d", ttl)
	}
	for _, command := range chunker.commands {
		if command == "KEYS" {
			t.Fatal("KEYS must never be used")
		}
	}
	for _, call := range chunker.scanCalls {
		if !strings.Contains(call, "match") || !strings.Contains(call, "user:*") {
			t.Errorf("SCAN without the MATCH pattern: %s", call)
		}
	}
}

func TestScanKeysGathersAcrossScanCallsAndStopsAtCount(t *testing.T) {
	source, server := newTestSource(t)
	for number := 0; number < 100; number++ {
		server.Set(fmt.Sprintf("k:%03d", number), "x")
	}
	chunker := hookChunker(source, 10)
	page, err := source.ScanKeys(context.Background(), core.KeyScanRequest{Count: 35})
	if err != nil {
		t.Fatal(err)
	}
	// 10-key SCAN replies: four calls reach 35 keys (40), the scan is not finished
	if len(page.Keys) != 40 || page.Done || page.Cursor != "40" || len(chunker.scanCalls) != 4 {
		t.Fatalf("got %d keys, done=%v, cursor=%s, %d scan calls", len(page.Keys), page.Done, page.Cursor, len(chunker.scanCalls))
	}
	// without a pattern no MATCH is sent ("*" is the same and cheaper)
	if strings.Contains(chunker.scanCalls[0], "match") {
		t.Errorf("unexpected MATCH: %s", chunker.scanCalls[0])
	}
}

func TestScanKeysRejectsBadCursorAndCapsCount(t *testing.T) {
	source, server := newTestSource(t)
	server.Set("a", "1")
	if _, err := source.ScanKeys(context.Background(), core.KeyScanRequest{Cursor: "abc"}); !errors.Is(err, core.ErrInvalidKeyValueRequest) {
		t.Errorf("bad cursor: %v", err)
	}
	if _, err := source.ScanKeys(context.Background(), core.KeyScanRequest{Cursor: "-1"}); !errors.Is(err, core.ErrInvalidKeyValueRequest) {
		t.Errorf("negative cursor: %v", err)
	}
	page, err := source.ScanKeys(context.Background(), core.KeyScanRequest{Count: 1_000_000})
	if err != nil || len(page.Keys) != 1 || !page.Done {
		t.Errorf("huge count: %+v, %v", page, err)
	}
	empty, err := source.ScanKeys(context.Background(), core.KeyScanRequest{Match: "nothing:*"})
	if err != nil || empty.Keys == nil || len(empty.Keys) != 0 || !empty.Done {
		t.Errorf("no match must give an empty (non-nil) list: %+v, %v", empty, err)
	}
}

func TestScanKeysShowsInvalidUTF8KeysAsHex(t *testing.T) {
	source, server := newTestSource(t)
	server.Set("bin\xff", "x")
	page, err := source.ScanKeys(context.Background(), core.KeyScanRequest{})
	if err != nil || len(page.Keys) != 1 || page.Keys[0].Key != `\x62696eff` {
		t.Fatalf("%+v, %v", page, err)
	}
}

func TestKeyDetail(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()
	server.Set("greeting", "hello")
	server.SetTTL("greeting", time.Minute)
	server.HSet("profile", "a", "1")
	server.HSet("profile", "b", "2")
	server.RPush("queue", "x", "y", "z")
	server.SAdd("tags", "t1")
	server.ZAdd("board", 1, "m")
	server.XAdd("events", "*", []string{"f", "v"})

	detail, err := source.KeyDetail(ctx, "greeting")
	if err != nil || detail.Type != "string" || detail.Length != 5 || detail.TTLMs < 50_000 || detail.TTLMs > 60_000 {
		t.Fatalf("string: %+v, %v", detail, err)
	}
	if detail.MemoryBytes == nil {
		t.Error("miniredis answers MEMORY USAGE, the size must be there")
	}
	// miniredis has no OBJECT ENCODING: the field is omitted, the call still succeeds
	if detail.Encoding != "" {
		t.Errorf("encoding: %q", detail.Encoding)
	}
	for key, want := range map[string]struct {
		keyType string
		length  int64
	}{"profile": {"hash", 2}, "queue": {"list", 3}, "tags": {"set", 1}, "board": {"zset", 1}, "events": {"stream", 1}} {
		detail, err := source.KeyDetail(ctx, key)
		if err != nil || detail.Type != want.keyType || detail.Length != want.length || detail.TTLMs != -1 {
			t.Errorf("%s: %+v, %v", key, detail, err)
		}
	}
	if _, err := source.KeyDetail(ctx, "missing"); !errors.Is(err, core.ErrKeyNotFound) {
		t.Errorf("missing key: %v", err)
	}
}

func TestKeyDetailOmitsMemoryAndEncodingWhenRefused(t *testing.T) {
	source, server := newTestSource(t)
	server.Set("a", "1")
	source.redisClient.AddHook(refuseCommands{"MEMORY", "OBJECT"})
	detail, err := source.KeyDetail(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if detail.MemoryBytes != nil || detail.Encoding != "" || detail.Type != "string" || detail.Length != 1 {
		t.Fatalf("%+v", detail)
	}
}

// refuseCommands makes the named commands fail with a Redis error reply, like a managed service that disables them.
type refuseCommands []string

func (refused refuseCommands) DialHook(next redis.DialHook) redis.DialHook { return next }
func (refused refuseCommands) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, command redis.Cmder) error {
		if refused.includes(command) {
			command.SetErr(serverErrorReply("ERR unknown command '" + command.Name() + "'"))
			return command.Err()
		}
		return next(ctx, command)
	}
}
func (refused refuseCommands) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, commands []redis.Cmder) error {
		for _, command := range commands {
			if refused.includes(command) {
				command.SetErr(serverErrorReply("ERR unknown command '" + command.Name() + "'"))
			}
		}
		remaining := make([]redis.Cmder, 0, len(commands))
		for _, command := range commands {
			if command.Err() == nil {
				remaining = append(remaining, command)
			}
		}
		return next(ctx, remaining)
	}
}
func (refused refuseCommands) includes(command redis.Cmder) bool {
	for _, name := range refused {
		if strings.EqualFold(name, command.Name()) {
			return true
		}
	}
	return false
}

type serverErrorReply string

func (serverError serverErrorReply) Error() string { return string(serverError) }
func (serverError serverErrorReply) RedisError()   {}

func TestDatabasesReadsInfoAndConfigWhenAvailable(t *testing.T) {
	source, _ := newTestSource(t)
	source.redisClient.AddHook(answerCommands{
		"INFO":   "# Keyspace\r\ndb0:keys=3,expires=1,avg_ttl=0\r\ndb4:keys=9,expires=0,avg_ttl=0\r\n",
		"CONFIG": []any{"databases", "32"},
	})
	databases, err := source.Databases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := core.KeyValueDatabases{Count: 32, Databases: []core.KeyValueDatabase{{Index: 0, Keys: 3, Expires: 1}, {Index: 4, Keys: 9}}}
	if !reflect.DeepEqual(databases, want) {
		t.Fatalf("got %+v, want %+v", databases, want)
	}
}

// answerCommands replaces the reply of the named commands (what a real server answers and miniredis does not).
type answerCommands map[string]any

func (answers answerCommands) DialHook(next redis.DialHook) redis.DialHook { return next }
func (answers answerCommands) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (answers answerCommands) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, command redis.Cmder) error {
		answer, replaced := answers[strings.ToUpper(command.Name())]
		if !replaced {
			return next(ctx, command)
		}
		switch typedCommand := command.(type) {
		case *redis.StringCmd:
			typedCommand.SetVal(answer.(string))
		case *redis.MapStringStringCmd:
			flat := answer.([]any)
			typedCommand.SetVal(map[string]string{flat[0].(string): flat[1].(string)})
		}
		return nil
	}
}

// typeOverride makes TYPE answer a module type name.
type typeOverride string

func (override typeOverride) DialHook(next redis.DialHook) redis.DialHook { return next }
func (override typeOverride) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (override typeOverride) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, command redis.Cmder) error {
		if typeCommand, isType := command.(*redis.StatusCmd); isType && strings.EqualFold(command.Name(), "type") {
			typeCommand.SetVal(string(override))
			return nil
		}
		return next(ctx, command)
	}
}

func newMiniredis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	return miniredis.RunT(t)
}
