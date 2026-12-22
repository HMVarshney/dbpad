// Package redissource is the Redis (and Valkey) module: one go-redis client
// per profile and database index, SCAN-based key browsing, value pages,
// transactional edits and a guarded command console.
package redissource

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

// callTimeout bounds every call to the server.
const callTimeout = 15 * time.Second

// defaultPort is used when the profile leaves the port at 0.
const defaultPort = 6379

// fallbackDatabaseCount is assumed when CONFIG GET databases is not allowed (ElastiCache).
const fallbackDatabaseCount = 16

// Source is one go-redis client (a connection pool) for one profile and one database index.
type Source struct {
	redisClient   *redis.Client
	profileName   string
	readOnly      bool
	databaseIndex int
	serverVersion string
}

var (
	_ core.KeyValueSource  = (*Source)(nil)
	_ core.VersionedSource = (*Source)(nil)
)

// Open is the core.Opener for Redis. databaseOverride "" means the profile's
// database, "" again means "0"; anything non-numeric is an error. It checks the
// server is reachable (PING) and reads its version (INFO server).
func Open(ctx context.Context, profile core.Profile, password string, databaseOverride string) (core.Source, error) {
	databaseText := databaseOverride
	if databaseText == "" {
		databaseText = profile.Database
	}
	databaseIndex, err := ParseDatabaseIndex(databaseText)
	if err != nil {
		return nil, err
	}
	port := profile.Port
	if port == 0 {
		port = defaultPort
	}
	options := &redis.Options{
		Addr:     net.JoinHostPort(profile.Host, strconv.Itoa(port)),
		Username: profile.User,
		Password: password,
		DB:       databaseIndex,
		// RESP2: replies keep the server's order (HGETALL is a flat array, like redis-cli shows it),
		// and no HELLO is sent, which older servers and proxies do not all understand.
		Protocol:        2,
		DialTimeout:     10 * time.Second,
		ReadTimeout:     callTimeout,
		WriteTimeout:    callTimeout,
		PoolSize:        4,
		MinIdleConns:    0,
		DisableIdentity: true,
	}
	if profile.TLS {
		options.TLSConfig = &tls.Config{ServerName: profile.Host, MinVersion: tls.VersionTLS12}
	}
	redisClient := redis.NewClient(options)

	probeCtx, cancelProbe := context.WithTimeout(ctx, callTimeout)
	defer cancelProbe()
	if err := redisClient.Ping(probeCtx).Err(); err != nil {
		_ = redisClient.Close()
		return nil, sanitizeError(err, password)
	}
	source := &Source{redisClient: redisClient, profileName: profile.Name, readOnly: profile.ReadOnly, databaseIndex: databaseIndex}
	// Best effort: a server that refuses INFO still works.
	if serverInfo, infoErr := redisClient.Info(probeCtx, "server").Result(); infoErr == nil {
		source.serverVersion = parseServerVersion(serverInfo)
	}
	return source, nil
}

// ParseDatabaseIndex reads a database index: "" is 0, anything else must be a non-negative integer.
func ParseDatabaseIndex(databaseText string) (int, error) {
	databaseText = strings.TrimSpace(databaseText)
	if databaseText == "" {
		return 0, nil
	}
	databaseIndex, err := strconv.Atoi(databaseText)
	if err != nil || databaseIndex < 0 {
		return 0, fmt.Errorf("redis database must be a non-negative number, got %q", databaseText)
	}
	return databaseIndex, nil
}

// parseServerVersion reads valkey_version when present (Valkey also reports a
// compatibility redis_version of 7.2.4), else redis_version.
func parseServerVersion(serverInfo string) string {
	redisVersion := ""
	for _, line := range strings.Split(serverInfo, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "valkey_version:"):
			return strings.TrimPrefix(line, "valkey_version:")
		case strings.HasPrefix(line, "redis_version:"):
			redisVersion = strings.TrimPrefix(line, "redis_version:")
		}
	}
	return redisVersion
}

// sanitizeError makes sure a password never reaches a message.
func sanitizeError(err error, password string) error {
	if password == "" || !strings.Contains(err.Error(), password) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), password, "***"))
}

func (source *Source) Kind() core.Kind { return core.KindRedis }

func (source *Source) Capabilities() []core.Capability {
	return []core.Capability{core.CapabilityKeyValue}
}

func (source *Source) Close() error { return source.redisClient.Close() }

// ServerVersion is redis_version, or valkey_version on Valkey.
func (source *Source) ServerVersion() string { return source.serverVersion }

// VersionSupported is always true: Redis 6/7 and Valkey are supported, unknown versions are tried anyway.
func (source *Source) VersionSupported() bool { return true }

// withTimeout gives one call its 15 s budget.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, callTimeout)
}

// Databases reads INFO keyspace (databases with keys) and CONFIG GET databases
// (how many exist, 16 when CONFIG is refused). When INFO is refused too, only
// the current database is reported, with DBSIZE as its key count.
func (source *Source) Databases(ctx context.Context) (core.KeyValueDatabases, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()

	result := core.KeyValueDatabases{Databases: []core.KeyValueDatabase{}, Count: fallbackDatabaseCount}
	if configValues, err := source.redisClient.ConfigGet(ctx, "databases").Result(); err == nil {
		if databaseCount, parseErr := strconv.Atoi(configValues["databases"]); parseErr == nil && databaseCount > 0 {
			result.Count = databaseCount
		}
	}
	keyspaceInfo, err := source.redisClient.Info(ctx, "keyspace").Result()
	if err != nil {
		keyCount, sizeErr := source.redisClient.DBSize(ctx).Result()
		if sizeErr != nil {
			return core.KeyValueDatabases{}, sizeErr
		}
		if keyCount > 0 {
			result.Databases = append(result.Databases, core.KeyValueDatabase{Index: source.databaseIndex, Keys: keyCount})
		}
	} else {
		result.Databases = parseKeyspace(keyspaceInfo)
	}
	if result.Count <= source.databaseIndex {
		result.Count = source.databaseIndex + 1
	}
	return result, nil
}

// parseKeyspace parses lines like "db0:keys=3,expires=1,avg_ttl=0".
func parseKeyspace(keyspaceInfo string) []core.KeyValueDatabase {
	databases := []core.KeyValueDatabase{}
	for _, line := range strings.Split(keyspaceInfo, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "db") {
			continue
		}
		name, statistics, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		databaseIndex, err := strconv.Atoi(strings.TrimPrefix(name, "db"))
		if err != nil {
			continue
		}
		database := core.KeyValueDatabase{Index: databaseIndex}
		for _, statistic := range strings.Split(statistics, ",") {
			statisticName, statisticValue, hasValue := strings.Cut(statistic, "=")
			if !hasValue {
				continue
			}
			number, parseErr := strconv.ParseInt(statisticValue, 10, 64)
			if parseErr != nil {
				continue
			}
			switch statisticName {
			case "keys":
				database.Keys = number
			case "expires":
				database.Expires = number
			}
		}
		databases = append(databases, database)
	}
	return databases
}
