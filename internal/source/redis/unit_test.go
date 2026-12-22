package redissource

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

func TestSplitCommandLine(t *testing.T) {
	testCases := []struct {
		name        string
		commandLine string
		want        []string
	}{
		{"plain", "GET user:1", []string{"GET", "user:1"}},
		{"extra whitespace", "  SET   a \t b  ", []string{"SET", "a", "b"}},
		{"empty line", "   ", []string{}},
		{"double quotes keep spaces", `SET "my key" "hello world"`, []string{"SET", "my key", "hello world"}},
		{"escaped double quote", `SET k "say \"hi\""`, []string{"SET", "k", `say "hi"`}},
		{"escapes", `SET k "a\nb\tc\\d"`, []string{"SET", "k", "a\nb\tc\\d"}},
		{"hex escape", `SET k "\x41\xff"`, []string{"SET", "k", "A\xff"}},
		{"invalid hex stays literal", `SET k "\xZZ"`, []string{"SET", "k", "xZZ"}},
		{"unknown escape drops backslash", `SET k "\q"`, []string{"SET", "k", "q"}},
		{"single quotes", `SET k 'it''s'`, nil},
		{"single quotes literal backslash", `SET k 'a\nb'`, []string{"SET", "k", `a\nb`}},
		{"escaped single quote", `SET k 'it\'s'`, []string{"SET", "k", "it's"}},
		{"double quote inside single quotes", `SET k 'say "hi"'`, []string{"SET", "k", `say "hi"`}},
		{"empty quoted argument", `SET k ""`, []string{"SET", "k", ""}},
		{"quote glued to text", `SET k a"b c"`, []string{"SET", "k", "ab c"}},
		{"unicode untouched", `SET k "héllo ✓"`, []string{"SET", "k", "héllo ✓"}},
		{"unterminated double quote", `SET k "abc`, nil},
		{"unterminated single quote", `SET k 'abc`, nil},
		{"closing quote followed by text", `SET k "a"b`, nil},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			arguments, err := SplitCommandLine(testCase.commandLine)
			if testCase.want == nil {
				if err == nil {
					t.Fatalf("want an error, got %q", arguments)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(arguments, testCase.want) {
				t.Fatalf("got %q, want %q", arguments, testCase.want)
			}
		})
	}
}

func TestQuoteArgumentRoundTrips(t *testing.T) {
	testCases := []struct {
		argument string
		want     string
	}{
		{"user:42", `"user:42"`},
		{"Rahul", `"Rahul"`},
		{"", `""`},
		{`say "hi"`, `"say \"hi\""`},
		{`back\slash`, `"back\\slash"`},
		{"line\nbreak\ttab\r", `"line\nbreak\ttab\r"`},
		{"\x00\x01\x7f", `"\x00\x01\x7f"`},
		{"\xff\xfe", `"\xff\xfe"`},
		{"héllo ✓", `"héllo ✓"`},
		{"bell\a back\b", `"bell\a back\b"`},
	}
	for _, testCase := range testCases {
		quoted := QuoteArgument(testCase.argument)
		if quoted != testCase.want {
			t.Errorf("QuoteArgument(%q) = %s, want %s", testCase.argument, quoted, testCase.want)
		}
		roundTripped, err := SplitCommandLine("X " + quoted)
		if err != nil || len(roundTripped) != 2 || roundTripped[1] != testCase.argument {
			t.Errorf("round trip of %q: %q, %v", testCase.argument, roundTripped, err)
		}
	}
}

func arguments(commandLine string) []string {
	split, err := SplitCommandLine(commandLine)
	if err != nil {
		panic(err)
	}
	return split
}

func TestNeverAllowed(t *testing.T) {
	for _, commandLine := range []string{
		"SELECT 1", "select 2", "MULTI", "EXEC", "DISCARD", "WATCH k", "UNWATCH", "SUBSCRIBE c", "PSUBSCRIBE c*", "SSUBSCRIBE c",
		"MONITOR", "SYNC", "PSYNC x y", "QUIT", "RESET", "CLIENT LIST", "client kill", "HELLO 3", "AUTH pw",
	} {
		if !IsNeverAllowed(arguments(commandLine)) {
			t.Errorf("%q must be never allowed", commandLine)
		}
	}
	for _, commandLine := range []string{"GET a", "FLUSHALL", "CONFIG GET x", "SCAN 0"} {
		if IsNeverAllowed(arguments(commandLine)) {
			t.Errorf("%q must not be never allowed", commandLine)
		}
	}
}

func TestReadAllowlist(t *testing.T) {
	allowed := []string{
		"GET a", "get a", "MGET a b", "OBJECT ENCODING a", "OBJECT FREQ a", "MEMORY USAGE a", "memory stats", "DBSIZE", "INFO", "INFO keyspace",
		"SCAN 0", "HSCAN h 0", "HGETALL h", "LRANGE l 0 -1", "SMEMBERS s", "ZRANGE z 0 -1 WITHSCORES", "XRANGE s - +", "XINFO STREAM s",
		"SLOWLOG GET 10", "SLOWLOG LEN", "LATENCY LATEST", "LATENCY HISTORY x", "CONFIG GET databases", "config get *",
		"ACL WHOAMI", "ACL CAT", "COMMAND", "COMMAND DOCS get", "JSON.GET k $", "PING", "TIME", "RANDOMKEY", "PFCOUNT p",
	}
	for _, commandLine := range allowed {
		if !IsReadAllowed(arguments(commandLine)) {
			t.Errorf("%q must be allowed on a read-only profile", commandLine)
		}
	}
	refused := []string{
		"SET a b", "DEL a", "FLUSHALL", "FLUSHDB", "KEYS *", "CONFIG SET maxmemory 1", "CONFIG", "CONFIG REWRITE", "MEMORY PURGE", "MEMORY",
		"SLOWLOG RESET", "LATENCY RESET", "ACL LIST", "ACL SETUSER x", "ACL", "EVAL 'return 1' 0", "SCRIPT FLUSH", "SORT l STORE d",
		"ZRANGESTORE d s 0 -1", "GEOSEARCHSTORE d s FROMMEMBER m BYRADIUS 1 km", "JSON.SET k $ 1", "PUBLISH c m", "EXPIRE a 1", "SHUTDOWN",
	}
	for _, commandLine := range refused {
		if IsReadAllowed(arguments(commandLine)) {
			t.Errorf("%q must not be allowed on a read-only profile", commandLine)
		}
	}
}

func TestDangerousCommands(t *testing.T) {
	dangerous := []string{
		"FLUSHALL", "flushdb", "FLUSHALL ASYNC", "KEYS *", "SHUTDOWN NOSAVE", "DEBUG SLEEP 1", "CONFIG SET maxmemory 1", "CONFIG", "CONFIG REWRITE",
		"CONFIG RESETSTAT", "SWAPDB 0 1", "MIGRATE h 6379 k 0 1000", "REPLICAOF NO ONE", "SLAVEOF h 1", "FAILOVER", "SCRIPT FLUSH", "script flush async",
		"FUNCTION FLUSH", "FUNCTION DELETE lib", "ACL SETUSER x on", "ACL DELUSER x", "ACL", "ACL LOG",
	}
	for _, commandLine := range dangerous {
		if !IsDangerous(arguments(commandLine)) {
			t.Errorf("%q must be dangerous", commandLine)
		}
	}
	safe := []string{
		"CONFIG GET maxmemory", "config get *", "ACL WHOAMI", "ACL LIST", "ACL CAT", "SCRIPT LOAD x", "SCRIPT EXISTS a", "FUNCTION LIST", "FUNCTION LOAD x",
		"GET a", "SET a b", "DEL a", "UNLINK a", "EVAL 'return 1' 0", "MEMORY USAGE a", "INFO",
	}
	for _, commandLine := range safe {
		if IsDangerous(arguments(commandLine)) {
			t.Errorf("%q must not be dangerous", commandLine)
		}
	}
}

func TestCheckPolicy(t *testing.T) {
	writable := &Source{profileName: "Cache"}
	readOnly := &Source{profileName: "Cache", readOnly: true}
	testCases := []struct {
		name         string
		source       *Source
		commandLine  string
		confirmation string
		wantReason   core.RefusalReason
	}{
		{"writable runs SET", writable, "SET a b", "", ""},
		{"writable CONFIG GET", writable, "CONFIG GET databases", "", ""},
		{"writable CONFIG SET needs confirm", writable, "CONFIG SET maxmemory 1", "", core.RefusalConfirmationRequired},
		{"writable CONFIG SET wrong confirm", writable, "CONFIG SET maxmemory 1", "cache", core.RefusalConfirmationRequired},
		{"writable CONFIG SET confirmed", writable, "CONFIG SET maxmemory 1", "Cache", ""},
		{"writable FLUSHALL needs confirm", writable, "FLUSHALL", "", core.RefusalConfirmationRequired},
		{"writable KEYS needs confirm", writable, "KEYS *", "", core.RefusalConfirmationRequired},
		{"writable ACL WHOAMI", writable, "ACL WHOAMI", "", ""},
		{"writable ACL LIST", writable, "ACL LIST", "", ""},
		{"writable SELECT is never allowed", writable, "SELECT 1", "Cache", core.RefusalNotSupported},
		{"writable MULTI is never allowed", writable, "MULTI", "", core.RefusalNotSupported},
		{"read-only GET", readOnly, "GET a", "", ""},
		{"read-only CONFIG GET", readOnly, "CONFIG GET x", "", ""},
		{"read-only SET", readOnly, "SET a b", "", core.RefusalReadOnly},
		{"read-only CONFIG SET", readOnly, "CONFIG SET maxmemory 1", "Cache", core.RefusalReadOnly},
		{"read-only FLUSHALL even confirmed", readOnly, "FLUSHALL", "Cache", core.RefusalReadOnly},
		{"read-only ACL WHOAMI", readOnly, "ACL WHOAMI", "", ""},
		{"read-only ACL LIST", readOnly, "ACL LIST", "", core.RefusalReadOnly},
		{"read-only CLIENT is never allowed", readOnly, "CLIENT LIST", "", core.RefusalNotSupported},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			refusal := testCase.source.checkPolicy(arguments(testCase.commandLine), testCase.confirmation)
			switch {
			case testCase.wantReason == "" && refusal != nil:
				t.Fatalf("refused: %v", refusal)
			case testCase.wantReason != "" && refusal == nil:
				t.Fatalf("want refusal %s, got none", testCase.wantReason)
			case refusal != nil && refusal.Reason != testCase.wantReason:
				t.Fatalf("got reason %s (%s), want %s", refusal.Reason, refusal.Message, testCase.wantReason)
			}
		})
	}
	refusal := readOnly.checkPolicy(arguments("config set maxmemory 1"), "")
	if refusal == nil || refusal.Message != "CONFIG SET is not allowed on a read-only connection" {
		t.Errorf("read-only message must name the command: %v", refusal)
	}
}

func TestConvertReply(t *testing.T) {
	testCases := []struct {
		name  string
		reply any
		want  any
	}{
		{"nil", nil, nil},
		{"integer", int64(42), int64(42)},
		{"big integer becomes a string", int64(math.MaxInt64), "9223372036854775807"},
		{"negative big integer", int64(math.MinInt64), "-9223372036854775808"},
		{"integer at the safe limit stays a number", int64(1<<53 - 1), int64(1<<53 - 1)},
		{"just beyond the safe limit", int64(1 << 53), "9007199254740992"},
		{"string", "hello", "hello"},
		{"invalid UTF-8 as hex", "\xff\xfe", `\xfffe`},
		{"nested array", []any{"a", int64(1), nil, []any{"b"}}, []any{"a", int64(1), nil, []any{"b"}}},
		{"error element", []any{redis.Nil, errors.New("ERR boom")}, []any{core.ReplyError{Error: "redis: nil"}, core.ReplyError{Error: "ERR boom"}}},
		{"float", 1.5, 1.5},
		{"infinity as text", math.Inf(1), "+Inf"},
		{"bool as integer", true, int64(1)},
		{
			"map sorted by key",
			map[any]any{"b": int64(2), "a": []any{"x"}},
			core.ReplyMap{Map: [][2]any{{"a", []any{"x"}}, {"b", int64(2)}}},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := ConvertReply(testCase.reply); !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("got %#v, want %#v", got, testCase.want)
			}
		})
	}
}

func TestBuildEditCommandsAndPreview(t *testing.T) {
	testCases := []struct {
		name    string
		keyType string
		edits   []core.KeyEdit
		want    []string
	}{
		{"string set", "string", []core.KeyEdit{{Op: "set", Value: `a "b"`}}, []string{`SET "user:42" "a \"b\"" KEEPTTL`}},
		{"hash", "hash", []core.KeyEdit{{Op: "hset", Field: "name", Value: "Rahul"}, {Op: "hdel", Field: "old"}},
			[]string{`HSET "user:42" "name" "Rahul"`, `HDEL "user:42" "old"`}},
		{"list", "list", []core.KeyEdit{{Op: "lset", Index: -1, Value: "x\ny"}, {Op: "rpush", Value: "z"}},
			[]string{`LSET "user:42" -1 "x\ny"`, `RPUSH "user:42" "z"`}},
		{"set", "set", []core.KeyEdit{{Op: "sadd", Member: "m"}, {Op: "srem", Member: "n"}}, []string{`SADD "user:42" "m"`, `SREM "user:42" "n"`}},
		{"zset", "zset", []core.KeyEdit{{Op: "zadd", Member: "m", Score: 1.5}, {Op: "zadd", Member: "n", Score: 3}, {Op: "zrem", Member: "o"}},
			[]string{`ZADD "user:42" 1.5 "m"`, `ZADD "user:42" 3 "n"`, `ZREM "user:42" "o"`}},
		{"stream", "stream", []core.KeyEdit{{Op: "xdel", ID: "1-0"}}, []string{`XDEL "user:42" "1-0"`}},
		{"generic on any type", "hash", []core.KeyEdit{{Op: "expire", TTLMs: 1500}, {Op: "persist"}, {Op: "unlink"}},
			[]string{`PEXPIRE "user:42" 1500`, `PERSIST "user:42"`, `UNLINK "user:42"`}},
		{"create a key", "", []core.KeyEdit{{Op: "hset", Field: "a", Value: "b"}, {Op: "hset", Field: "c", Value: "d"}, {Op: "expire", TTLMs: 1000}},
			[]string{`HSET "user:42" "a" "b"`, `HSET "user:42" "c" "d"`, `PEXPIRE "user:42" 1000`}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			commands, err := buildEditCommands("user:42", testCase.keyType, testCase.edits)
			if err != nil {
				t.Fatal(err)
			}
			if got := previewTexts(commands); !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("got %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestBuildEditCommandsRejectsBadEdits(t *testing.T) {
	testCases := []struct {
		name    string
		keyType string
		edits   []core.KeyEdit
	}{
		{"no edits", "string", nil},
		{"unknown operation", "string", []core.KeyEdit{{Op: "flushall"}}},
		{"operation of another type", "string", []core.KeyEdit{{Op: "hset", Field: "a", Value: "b"}}},
		{"two types when creating", "", []core.KeyEdit{{Op: "sadd", Member: "a"}, {Op: "rpush", Value: "b"}}},
		{"expire without ttl", "string", []core.KeyEdit{{Op: "expire"}}},
		{"expire negative ttl", "string", []core.KeyEdit{{Op: "expire", TTLMs: -5}}},
	}
	for _, testCase := range testCases {
		_, err := buildEditCommands("k", testCase.keyType, testCase.edits)
		if !errors.Is(err, core.ErrInvalidKeyValueRequest) {
			t.Errorf("%s: got %v, want ErrInvalidKeyValueRequest", testCase.name, err)
		}
	}
}

func TestRedactedStatement(t *testing.T) {
	testCases := []struct {
		commandLine string
		want        string
	}{
		{"GET a", "GET a"},
		{"CONFIG SET requirepass hunter2", `CONFIG "SET" "requirepass" "***"`},
		{"CONFIG SET maxmemory 1mb", "CONFIG SET maxmemory 1mb"},
		{`ACL SETUSER bob on >hunter2 ~* +@all`, `ACL "SETUSER" "bob" "on" ">***" "~*" "+@all"`},
		{"MIGRATE h 6379 k 0 1000 AUTH hunter2", `MIGRATE "h" "6379" "k" "0" "1000" "AUTH" "***"`},
		{"MIGRATE h 6379 k 0 1000 AUTH2 user hunter2", `MIGRATE "h" "6379" "k" "0" "1000" "AUTH2" "user" "***"`},
	}
	for _, testCase := range testCases {
		if got := redactedStatement(testCase.commandLine, arguments(testCase.commandLine)); got != testCase.want {
			t.Errorf("%q -> %s, want %s", testCase.commandLine, got, testCase.want)
		}
	}
}

func TestParseKeyspaceAndVersion(t *testing.T) {
	databases := parseKeyspace("# Keyspace\r\ndb0:keys=3,expires=1,avg_ttl=0\r\ndb5:keys=10,expires=0,avg_ttl=0,subexpiry=0\r\n")
	want := []core.KeyValueDatabase{{Index: 0, Keys: 3, Expires: 1}, {Index: 5, Keys: 10}}
	if !reflect.DeepEqual(databases, want) {
		t.Fatalf("got %+v, want %+v", databases, want)
	}
	if got := parseServerVersion("# Server\r\nredis_version:7.2.4\r\nos:Linux\r\n"); got != "7.2.4" {
		t.Errorf("redis version: %q", got)
	}
	if got := parseServerVersion("# Server\r\nredis_version:7.2.4\r\nvalkey_version:8.0.1\r\n"); got != "8.0.1" {
		t.Errorf("valkey version: %q", got)
	}
}

func TestTrimIncompleteRune(t *testing.T) {
	cutInsideEuroSign := "ab" + "\u20ac"[:2] // a 3-byte rune cut after 2 bytes
	if got := trimIncompleteRune(cutInsideEuroSign); got != "ab" {
		t.Errorf("got %q", got)
	}
	if got := trimIncompleteRune("abc"); got != "abc" {
		t.Errorf("got %q", got)
	}
	if got := trimIncompleteRune("\xff\xfe\xfd\xfc\xfb"); got != "\xff\xfe\xfd\xfc\xfb" {
		t.Errorf("binary must stay as it is, got %q", got)
	}
}

func TestParseDatabaseIndex(t *testing.T) {
	for databaseText, want := range map[string]int{"": 0, "0": 0, " 7 ": 7, "15": 15} {
		if got, err := ParseDatabaseIndex(databaseText); err != nil || got != want {
			t.Errorf("%q: got %d, %v", databaseText, got, err)
		}
	}
	for _, databaseText := range []string{"abc", "-1", "1.5", "db0"} {
		if _, err := ParseDatabaseIndex(databaseText); err == nil {
			t.Errorf("%q must be refused", databaseText)
		}
	}
}
