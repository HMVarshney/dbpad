package redissource

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"dbpad/internal/core"
)

// TestRealServer runs against a real Redis/Valkey: DBPAD_TEST_REDIS_ADDR=127.0.0.1:6379 (a throwaway server;
// it only touches keys under a unique "dbpad-test:<nanoseconds>:" prefix in database 15 and removes them).
func TestRealServer(t *testing.T) {
	address := os.Getenv("DBPAD_TEST_REDIS_ADDR")
	if address == "" {
		t.Skip("DBPAD_TEST_REDIS_ADDR not set")
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portText)
	ctx := context.Background()
	openedSource, err := Open(ctx, core.Profile{Name: "real", Kind: core.KindRedis, Host: host, Port: port}, os.Getenv("DBPAD_TEST_REDIS_PASSWORD"), "15")
	if err != nil {
		t.Fatal(err)
	}
	source := openedSource.(*Source)
	defer source.Close()
	prefix := fmt.Sprintf("dbpad-test:%d:", time.Now().UnixNano())
	defer func() {
		page, _ := source.ScanKeys(ctx, core.KeyScanRequest{Match: prefix + "*", Count: 5000})
		for _, keyInfo := range page.Keys {
			_, _ = source.Execute(ctx, "UNLINK "+QuoteArgument(keyInfo.Key), "")
		}
	}()
	if source.ServerVersion() == "" {
		t.Error("server version")
	}
	run := func(commandLine string) {
		t.Helper()
		result, err := source.Execute(ctx, commandLine, "")
		if err != nil {
			t.Fatal(err)
		}
		if replyError, isError := result.Reply.(core.ReplyError); isError {
			t.Fatalf("%s: %s", commandLine, replyError.Error)
		}
	}
	run("SET " + prefix + "string hello")
	run("HSET " + prefix + "hash a 1 b 2")
	run("RPUSH " + prefix + "list x y z")
	run("SADD " + prefix + "set m1 m2")
	run("ZADD " + prefix + "zset 1 a 2 b")
	run("XADD " + prefix + "stream 1-1 f v")

	databases, err := source.Databases(ctx)
	if err != nil || databases.Count < 16 || len(databases.Databases) == 0 {
		t.Fatalf("databases: %+v, %v", databases, err)
	}
	page, err := source.ScanKeys(ctx, core.KeyScanRequest{Match: prefix + "*"})
	if err != nil || len(page.Keys) != 6 {
		t.Fatalf("scan: %+v, %v", page, err)
	}
	for _, name := range []string{"string", "hash", "list", "set", "zset", "stream"} {
		detail, err := source.KeyDetail(ctx, prefix+name)
		if err != nil || detail.Type != name || detail.Length == 0 || detail.MemoryBytes == nil || detail.Encoding == "" {
			t.Errorf("%s detail: %+v, %v", name, detail, err)
		}
		valuePage, err := source.ValuePage(ctx, core.ValuePageRequest{Key: prefix + name})
		if err != nil || len(valuePage.Rows) == 0 {
			t.Errorf("%s value: %+v, %v", name, valuePage, err)
		}
	}
	if _, err := source.ApplyEdits(ctx, prefix+"hash", "hash", []core.KeyEdit{{Op: "hset", Field: "c", Value: "3"}, {Op: "hdel", Field: "a"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.ApplyEdits(ctx, prefix+"hash", "string", []core.KeyEdit{{Op: "set", Value: "x"}}); err == nil {
		t.Error("type mismatch must fail")
	}
}
