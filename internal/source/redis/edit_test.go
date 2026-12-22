package redissource

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
)

func TestApplyEditsRunInOneMultiExec(t *testing.T) {
	source, server := newTestSource(t)
	server.HSet("user:42", "name", "Old")
	server.HSet("user:42", "gone", "x")
	recorder := hookChunker(source, 0)

	commands, err := source.ApplyEdits(context.Background(), "user:42", "hash", []core.KeyEdit{
		{Op: "hset", Field: "name", Value: "Rahul"},
		{Op: "hset", Field: "city", Value: "Pune"},
		{Op: "hdel", Field: "gone"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCommands := []string{`HSET "user:42" "name" "Rahul"`, `HSET "user:42" "city" "Pune"`, `HDEL "user:42" "gone"`}
	if !reflect.DeepEqual(commands, wantCommands) {
		t.Fatalf("got %q", commands)
	}
	if got := server.HGet("user:42", "name"); got != "Rahul" {
		t.Errorf("name = %q", got)
	}
	if got := server.HGet("user:42", "gone"); got != "" {
		t.Errorf("gone = %q", got)
	}

	multiCount, execCount := 0, 0
	transactionStart, transactionEnd := -1, -1
	for position, name := range recorder.commands {
		switch name {
		case "MULTI":
			multiCount++
			transactionStart = position
		case "EXEC":
			execCount++
			transactionEnd = position
		}
	}
	if multiCount != 1 || execCount != 1 {
		t.Fatalf("want one MULTI/EXEC, saw %v", recorder.commands)
	}
	if got := strings.Join(recorder.commands[transactionStart:transactionEnd+1], " "); got != "MULTI HSET HSET HDEL EXEC" {
		t.Errorf("transaction body: %s", got)
	}
}

func TestApplyEditsEveryOperation(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()
	apply := func(key string, keyType string, edits ...core.KeyEdit) {
		t.Helper()
		if _, err := source.ApplyEdits(ctx, key, keyType, edits); err != nil {
			t.Fatalf("%s %v: %v", key, edits, err)
		}
	}

	// string: SET keeps the TTL
	server.Set("text", "old")
	server.SetTTL("text", time.Minute)
	apply("text", "string", core.KeyEdit{Op: "set", Value: "new"})
	if got, _ := server.Get("text"); got != "new" {
		t.Errorf("string = %q", got)
	}
	if server.TTL("text") <= 0 {
		t.Error("SET must keep the TTL (KEEPTTL)")
	}

	// list
	server.RPush("queue", "a", "b")
	apply("queue", "list", core.KeyEdit{Op: "lset", Index: 0, Value: "A"}, core.KeyEdit{Op: "rpush", Value: "c"})
	if got, _ := server.List("queue"); !reflect.DeepEqual(got, []string{"A", "b", "c"}) {
		t.Errorf("list = %v", got)
	}

	// set
	server.SAdd("tags", "x", "y")
	apply("tags", "set", core.KeyEdit{Op: "sadd", Member: "z"}, core.KeyEdit{Op: "srem", Member: "x"})
	if got, _ := server.Members("tags"); !reflect.DeepEqual(got, []string{"y", "z"}) {
		t.Errorf("set = %v", got)
	}

	// zset
	server.ZAdd("board", 1, "a")
	server.ZAdd("board", 2, "b")
	apply("board", "zset", core.KeyEdit{Op: "zadd", Member: "c", Score: 3.5}, core.KeyEdit{Op: "zrem", Member: "a"})
	if score, _ := server.ZScore("board", "c"); score != 3.5 {
		t.Errorf("score = %v", score)
	}
	if members, _ := server.ZMembers("board"); !reflect.DeepEqual(members, []string{"b", "c"}) {
		t.Errorf("zset = %v", members)
	}

	// stream
	streamID, _ := server.XAdd("events", "1-0", []string{"f", "v"})
	server.XAdd("events", "2-0", []string{"f", "w"})
	apply("events", "stream", core.KeyEdit{Op: "xdel", ID: streamID})
	if entries, _ := server.Stream("events"); len(entries) != 1 || entries[0].ID != "2-0" {
		t.Errorf("stream = %v", entries)
	}

	// expire, persist, unlink (any type)
	apply("tags", "set", core.KeyEdit{Op: "expire", TTLMs: 5000})
	if ttl := server.TTL("tags"); ttl <= 0 || ttl > 5*time.Second {
		t.Errorf("ttl after expire = %v", ttl)
	}
	apply("tags", "set", core.KeyEdit{Op: "persist"})
	if ttl := server.TTL("tags"); ttl != 0 {
		t.Errorf("ttl after persist = %v", ttl)
	}
	apply("tags", "set", core.KeyEdit{Op: "unlink"})
	if server.Exists("tags") {
		t.Error("unlink must delete the key")
	}
}

func TestApplyEditsCreatesAKeyOnlyWhenItDoesNotExist(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()
	if _, err := source.ApplyEdits(ctx, "fresh", "", []core.KeyEdit{{Op: "hset", Field: "a", Value: "b"}, {Op: "expire", TTLMs: 60_000}}); err != nil {
		t.Fatal(err)
	}
	if server.HGet("fresh", "a") != "b" || server.TTL("fresh") <= 0 {
		t.Error("created key")
	}
	_, err := source.ApplyEdits(ctx, "fresh", "", []core.KeyEdit{{Op: "hset", Field: "a", Value: "overwritten"}})
	if !errors.Is(err, core.ErrKeyTypeMismatch) || !strings.Contains(err.Error(), "hash") {
		t.Errorf("creating over an existing key: %v", err)
	}
	if server.HGet("fresh", "a") != "b" {
		t.Error("nothing may run after a type mismatch")
	}
}

func TestApplyEditsTypeMismatch(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()
	server.Set("text", "x")

	_, err := source.ApplyEdits(ctx, "text", "hash", []core.KeyEdit{{Op: "hset", Field: "a", Value: "b"}})
	if !errors.Is(err, core.ErrKeyTypeMismatch) || !strings.Contains(err.Error(), "string") {
		t.Fatalf("hash edit on a string: %v", err)
	}
	if got, _ := server.Get("text"); got != "x" {
		t.Error("the key must be untouched")
	}
	_, err = source.ApplyEdits(ctx, "missing", "string", []core.KeyEdit{{Op: "set", Value: "x"}})
	if !errors.Is(err, core.ErrKeyTypeMismatch) || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("editing a deleted key: %v", err)
	}
	if server.Exists("missing") {
		t.Error("a mismatch must not create the key")
	}
}

func TestApplyEditsReportsAServerErrorOfTheTransaction(t *testing.T) {
	source, server := newTestSource(t)
	server.RPush("queue", "a")
	_, err := source.ApplyEdits(context.Background(), "queue", "list", []core.KeyEdit{{Op: "lset", Index: 9, Value: "x"}})
	if err == nil || errors.Is(err, core.ErrKeyTypeMismatch) || errors.Is(err, core.ErrInvalidKeyValueRequest) {
		t.Fatalf("LSET out of range must surface the server's error, got %v", err)
	}
}

func TestPreviewEditsMatchesApply(t *testing.T) {
	source, _ := newTestSource(t)
	edits := []core.KeyEdit{{Op: "hset", Field: "name", Value: "Rahul \"R\""}}
	preview, err := source.PreviewEdits("user:42", "hash", edits)
	if err != nil || !reflect.DeepEqual(preview, []string{`HSET "user:42" "name" "Rahul \"R\""`}) {
		t.Fatalf("%q, %v", preview, err)
	}
	if _, err := source.PreviewEdits("k", "hash", []core.KeyEdit{{Op: "set", Value: "x"}}); !errors.Is(err, core.ErrInvalidKeyValueRequest) {
		t.Errorf("%v", err)
	}
}

func TestExecuteRunsCommandsAndConvertsReplies(t *testing.T) {
	source, server := newTestSource(t)
	ctx := context.Background()
	run := func(commandLine string) any {
		t.Helper()
		result, err := source.Execute(ctx, commandLine, "")
		if err != nil {
			t.Fatalf("%s: %v", commandLine, err)
		}
		if result.HistoryStatement != commandLine {
			t.Errorf("history statement %q", result.HistoryStatement)
		}
		return result.Reply
	}
	if reply := run(`SET "my key" "hello world"`); reply != "OK" {
		t.Errorf("SET: %#v", reply)
	}
	if got, _ := server.Get("my key"); got != "hello world" {
		t.Errorf("quoted arguments: %q", got)
	}
	if reply := run(`GET "my key"`); reply != "hello world" {
		t.Errorf("GET: %#v", reply)
	}
	if reply := run("GET nothing"); reply != nil {
		t.Errorf("nil reply: %#v", reply)
	}
	run("HSET h a 1 b 2")
	if reply := run("HGETALL h"); !reflect.DeepEqual(reply, []any{"a", "1", "b", "2"}) {
		t.Errorf("HGETALL (RESP2 flat array): %#v", reply)
	}
	if reply := run("INCRBY counter 9007199254740993"); reply != "9007199254740993" {
		t.Errorf("big integer must be a string: %#v", reply)
	}
	if reply := run(`SET bin "\xff\xfe"`); reply != "OK" {
		t.Fatal(reply)
	}
	if reply := run("GET bin"); reply != `\xfffe` {
		t.Errorf("invalid UTF-8: %#v", reply)
	}
	if reply := run("DBSIZE"); reply != int64(4) {
		t.Errorf("DBSIZE: %#v", reply)
	}
}

func TestExecuteRedisErrorIsAReplyNotAnError(t *testing.T) {
	source, server := newTestSource(t)
	server.Set("text", "x")
	result, err := source.Execute(context.Background(), "HGETALL text", "")
	if err != nil {
		t.Fatalf("a server error reply is a normal result: %v", err)
	}
	replyError, isError := result.Reply.(core.ReplyError)
	if !isError || !strings.Contains(replyError.Error, "WRONGTYPE") {
		t.Fatalf("%#v", result.Reply)
	}
	if result.HistoryStatement != "HGETALL text" {
		t.Errorf("a failed command still belongs in the history: %q", result.HistoryStatement)
	}
	unknown, _ := source.Execute(context.Background(), "NOSUCHCOMMAND", "")
	if _, isError := unknown.Reply.(core.ReplyError); !isError {
		t.Errorf("unknown command: %#v", unknown.Reply)
	}
}

func TestExecuteRefusals(t *testing.T) {
	server := newMiniredis(t)
	writable := openSource(t, server, nil)
	readOnly := openSource(t, server, func(profile *core.Profile) { profile.ReadOnly = true })
	ctx := context.Background()
	server.Set("a", "1")

	expectRefusal := func(source *Source, commandLine string, confirmation string, wantReason core.RefusalReason) {
		t.Helper()
		result, err := source.Execute(ctx, commandLine, confirmation)
		var refusal *core.CommandRefusal
		if !errors.As(err, &refusal) || refusal.Reason != wantReason {
			t.Fatalf("%s: got %v, want refusal %s", commandLine, err, wantReason)
		}
		if result.HistoryStatement != "" {
			t.Errorf("a refused command is not recorded: %q", result.HistoryStatement)
		}
	}
	expectRefusal(writable, "SELECT 1", "", core.RefusalNotSupported)
	expectRefusal(writable, "MULTI", "", core.RefusalNotSupported)
	expectRefusal(writable, "", "", core.RefusalInvalid)
	expectRefusal(writable, `GET "unterminated`, "", core.RefusalInvalid)
	expectRefusal(writable, "FLUSHALL", "", core.RefusalConfirmationRequired)
	expectRefusal(writable, "FLUSHALL", "nope", core.RefusalConfirmationRequired)
	expectRefusal(readOnly, "SET a 2", "", core.RefusalReadOnly)
	expectRefusal(readOnly, "FLUSHALL", "Cache", core.RefusalReadOnly)
	if got, _ := server.Get("a"); got != "1" {
		t.Fatal("a refused command must not reach the server")
	}
	if result, err := readOnly.Execute(ctx, "GET a", ""); err != nil || result.Reply != "1" {
		t.Errorf("read-only GET: %#v, %v", result.Reply, err)
	}
	if result, err := writable.Execute(ctx, "FLUSHALL", "Cache"); err != nil || result.Reply != "OK" {
		t.Errorf("confirmed FLUSHALL: %#v, %v", result.Reply, err)
	}
	if server.Exists("a") {
		t.Error("the confirmed FLUSHALL must run")
	}
}

func TestExecuteMasksSecretsInTheHistoryStatement(t *testing.T) {
	source, _ := newTestSource(t)
	result, err := source.Execute(context.Background(), "CONFIG SET requirepass hunter2", "Cache")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(result.HistoryStatement, "hunter2") || !strings.Contains(result.HistoryStatement, "***") {
		t.Errorf("history statement %q", result.HistoryStatement)
	}
}
