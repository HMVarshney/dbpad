package redissource

import (
	"fmt"
	"strings"

	"dbpad/internal/core"
)

// neverAllowedCommands are not run by dbpad on any profile: they change connection state (the
// clients are pooled and shared) or hold the connection open.
var neverAllowedCommands = setOf(
	"SELECT", "MULTI", "EXEC", "DISCARD", "WATCH", "UNWATCH", "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE",
	"MONITOR", "SYNC", "PSYNC", "QUIT", "RESET", "CLIENT", "HELLO", "AUTH",
)

// readAllowlist maps a command to the subcommands allowed on read-only profiles; nil = any subcommand.
var readAllowlist = map[string]map[string]bool{
	"GET": nil, "GETRANGE": nil, "MGET": nil, "STRLEN": nil, "EXISTS": nil, "TYPE": nil, "TTL": nil, "PTTL": nil,
	"EXPIRETIME": nil, "PEXPIRETIME": nil, "OBJECT": nil,
	"MEMORY": setOf("USAGE", "STATS"),
	"DBSIZE": nil, "INFO": nil, "PING": nil, "ECHO": nil, "TIME": nil, "LASTSAVE": nil,
	"SCAN": nil, "HSCAN": nil, "SSCAN": nil, "ZSCAN": nil,
	"HGET": nil, "HMGET": nil, "HGETALL": nil, "HKEYS": nil, "HVALS": nil, "HLEN": nil, "HEXISTS": nil, "HSTRLEN": nil, "HRANDFIELD": nil,
	"LRANGE": nil, "LINDEX": nil, "LLEN": nil, "LPOS": nil,
	"SMEMBERS": nil, "SISMEMBER": nil, "SMISMEMBER": nil, "SCARD": nil, "SRANDMEMBER": nil, "SINTER": nil, "SUNION": nil, "SDIFF": nil, "SINTERCARD": nil,
	"ZRANGE": nil, "ZREVRANGE": nil, "ZRANGEBYSCORE": nil, "ZREVRANGEBYSCORE": nil, "ZRANGEBYLEX": nil, "ZREVRANGEBYLEX": nil,
	"ZSCORE": nil, "ZMSCORE": nil, "ZRANK": nil, "ZREVRANK": nil, "ZCARD": nil, "ZCOUNT": nil, "ZLEXCOUNT": nil, "ZRANDMEMBER": nil,
	"XRANGE": nil, "XREVRANGE": nil, "XLEN": nil, "XINFO": nil, "XPENDING": nil,
	"GEOPOS": nil, "GEODIST": nil, "GEOSEARCH": nil, "GEOHASH": nil,
	"PFCOUNT": nil, "BITCOUNT": nil, "BITPOS": nil, "GETBIT": nil, "RANDOMKEY": nil,
	"SLOWLOG":  setOf("GET", "LEN"),
	"LATENCY":  setOf("LATEST", "HISTORY"),
	"CONFIG":   setOf("GET"),
	"ACL":      setOf("WHOAMI", "CAT"),
	"COMMAND":  nil,
	"JSON.GET": nil, "JSON.MGET": nil, "JSON.TYPE": nil, "JSON.STRLEN": nil, "JSON.ARRLEN": nil, "JSON.OBJKEYS": nil, "JSON.OBJLEN": nil,
}

// dangerRule: with dangerousSubcommands only those are dangerous; otherwise the whole command is, except safeSubcommands.
type dangerRule struct {
	dangerousSubcommands map[string]bool // when set, only these subcommands are dangerous
	safeSubcommands      map[string]bool // these subcommands are never dangerous
}

// dangerousCommands need the typed connection name on writable profiles.
var dangerousCommands = map[string]dangerRule{
	"FLUSHALL": {}, "FLUSHDB": {}, "KEYS": {}, "SHUTDOWN": {}, "DEBUG": {}, "SWAPDB": {}, "MIGRATE": {},
	"REPLICAOF": {}, "SLAVEOF": {}, "FAILOVER": {},
	"CONFIG":   {safeSubcommands: setOf("GET")},
	"SCRIPT":   {dangerousSubcommands: setOf("FLUSH")},
	"FUNCTION": {dangerousSubcommands: setOf("FLUSH", "DELETE")},
	"ACL":      {safeSubcommands: setOf("WHOAMI", "LIST", "CAT")},
}

func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// commandNames returns the upper-cased command and first subcommand of a split command line.
func commandNames(arguments []string) (command string, subcommand string) {
	command = strings.ToUpper(arguments[0])
	if len(arguments) > 1 {
		subcommand = strings.ToUpper(arguments[1])
	}
	return command, subcommand
}

// IsNeverAllowed reports commands dbpad refuses on every profile.
func IsNeverAllowed(arguments []string) bool {
	command, _ := commandNames(arguments)
	return neverAllowedCommands[command]
}

// IsReadAllowed reports commands that run on a read-only profile.
func IsReadAllowed(arguments []string) bool {
	command, subcommand := commandNames(arguments)
	allowedSubcommands, listed := readAllowlist[command]
	if !listed {
		return false
	}
	return allowedSubcommands == nil || allowedSubcommands[subcommand]
}

// IsDangerous reports commands that need the typed connection name on writable profiles.
func IsDangerous(arguments []string) bool {
	command, subcommand := commandNames(arguments)
	rule, listed := dangerousCommands[command]
	if !listed {
		return false
	}
	if rule.dangerousSubcommands != nil {
		return rule.dangerousSubcommands[subcommand]
	}
	return !rule.safeSubcommands[subcommand]
}

// checkPolicy decides whether a split command may be sent for this profile.
func (source *Source) checkPolicy(arguments []string, confirmation string) *core.CommandRefusal {
	command, _ := commandNames(arguments)
	switch {
	case IsNeverAllowed(arguments):
		message := fmt.Sprintf("%s is not supported in dbpad", command)
		if command == "SELECT" {
			message += ": use the database selector"
		}
		return &core.CommandRefusal{Reason: core.RefusalNotSupported, Message: message}
	case source.readOnly && !IsReadAllowed(arguments):
		return &core.CommandRefusal{Reason: core.RefusalReadOnly, Message: fmt.Sprintf("%s is not allowed on a read-only connection", describeCommand(arguments))}
	case !source.readOnly && IsDangerous(arguments) && confirmation != source.profileName:
		return &core.CommandRefusal{
			Reason:  core.RefusalConfirmationRequired,
			Message: fmt.Sprintf("%s is a dangerous command: type the connection name %q to confirm.", describeCommand(arguments), source.profileName),
		}
	}
	return nil
}

// commandsWithSubcommands are named with their subcommand in messages ("CONFIG SET").
var commandsWithSubcommands = setOf("CONFIG", "ACL", "SCRIPT", "FUNCTION", "MEMORY", "SLOWLOG", "LATENCY")

func describeCommand(arguments []string) string {
	command, subcommand := commandNames(arguments)
	if commandsWithSubcommands[command] && subcommand != "" {
		return command + " " + subcommand
	}
	return command
}
