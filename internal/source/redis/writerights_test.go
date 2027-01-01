package redissource

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"dbpad/internal/core"
)

// TestWriteRightsOnRealServer makes its own users on the throwaway server of DBPAD_TEST_REDIS_ADDR and removes them.
func TestWriteRightsOnRealServer(t *testing.T) {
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
	profile := core.Profile{Name: "rights", Kind: core.KindRedis, Host: host, Port: port}
	opened, err := Open(ctx, profile, os.Getenv("DBPAD_TEST_REDIS_PASSWORD"), "15")
	if err != nil {
		t.Fatal(err)
	}
	owner := opened.(*Source)
	defer owner.Close()
	changes := func() string {
		t.Helper()
		persistence, err := owner.redisClient.Info(ctx, "persistence").Result()
		if err != nil {
			t.Fatal(err)
		}
		_, afterName, found := strings.Cut(persistence, "rdb_changes_since_last_save:")
		if !found {
			t.Fatal("no change counter")
		}
		count, _, _ := strings.Cut(afterName, "\r\n")
		return count
	}
	const userName = "dbpad-test-rights"
	defer owner.redisClient.Do(ctx, "acl", "deluser", userName)
	for _, testCase := range []struct{ rules, want, wantError string }{
		{"~* +@read +ping +select", "", ""},
		{"~* +@all -@write -@dangerous", "", ""},
		{"~* +@all", "keys, with SET, EXPIRE, HINCRBY, LINSERT, SPOP, ZADD, XADD", ""},
		{"~* +@read +ping +select +hincrby", "keys, with HINCRBY", ""},
		{"~shop:* +@all", "", "not on every key"},
	} {
		arguments := []any{"acl", "setuser", userName, "reset", "on", ">rights-secret"}
		for _, rule := range strings.Fields(testCase.rules) {
			arguments = append(arguments, rule)
		}
		if err := owner.redisClient.Do(ctx, arguments...).Err(); err != nil {
			t.Fatal(err)
		}
		profile.User, profile.ReadOnly = userName, true
		openedSource, err := Open(ctx, profile, "rights-secret", "15")
		if err != nil {
			t.Fatalf("%s: %v", testCase.rules, err)
		}
		changesBefore := changes()
		rights, err := openedSource.(*Source).WriteRights(ctx)
		_ = openedSource.Close()
		if strings.Join(rights, "; ") != testCase.want || (err == nil) != (testCase.wantError == "") || (err != nil && !strings.Contains(err.Error(), testCase.wantError)) {
			t.Errorf("%s: %q %v", testCase.rules, rights, err)
		}
		if changesAfter := changes(); changesAfter != changesBefore {
			t.Errorf("%s: the check changed data (%s → %s)", testCase.rules, changesBefore, changesAfter)
		}
	}
}

type serverReply string

func (reply serverReply) Error() string { return string(reply) }
func (serverReply) RedisError()         {}

func TestReadWriteAnswer(t *testing.T) {
	for reply, want := range map[string]writeAnswer{
		"NOPERM this user has no permissions to run the 'set' command or its subcommand":  writeRefused, // Redis 6
		"NOPERM User reader has no permissions to run the 'set' command":                  writeRefused,
		"NOPERM this user has no permissions to access one of the keys used as arguments": writeKeyRefused,
		"NOPERM No permissions to access a key":                                           writeKeyRefused,
		"ERR syntax error":                                                                writeAllowed,
		"ERR unknown command 'set'":                                                       writeRefused,
		"OOM command not allowed when used memory > 'maxmemory'.":                         writeAllowed,
		"READONLY You can't write against a read only replica.":                           writeUnknown,
		"LOADING Redis is loading the dataset in memory":                                  writeUnknown,
	} {
		if got := readWriteAnswer(serverReply(reply)); got != want {
			t.Errorf("%q: %v, want %v", reply, got, want)
		}
	}
	if got := readWriteAnswer(context.DeadlineExceeded); got != writeUnknown {
		t.Errorf("timeout: %v", got)
	}
}
