package redissource

import (
	"context"
	"fmt"
	"strconv"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

const (
	defaultKeyPageCount = 1000
	maxKeyPageCount     = 5000
	// scanBatchSize is the largest COUNT hint of a SCAN call; a smaller page uses its own size, so that it stays small.
	scanBatchSize = 1000
	// maxScannedKeys bounds the work of one page: a sparse MATCH on a huge keyspace returns what it found so far.
	maxScannedKeys = 50_000
	// maxScanCalls bounds the round trips of a small page.
	maxScanCalls = 100
)

// ScanKeys repeats SCAN cursor [MATCH match] COUNT n until at least request.Count keys are gathered, about 50,000
// were looked at or the scan ended; then TYPE and PTTL for the page in one pipeline. Never KEYS.
func (source *Source) ScanKeys(ctx context.Context, request core.KeyScanRequest) (core.KeyPage, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()

	wantedKeys := request.Count
	if wantedKeys <= 0 {
		wantedKeys = defaultKeyPageCount
	}
	wantedKeys = min(wantedKeys, maxKeyPageCount)
	cursor, err := parseCursor(request.Cursor)
	if err != nil {
		return core.KeyPage{}, err
	}
	match := request.Match
	if match == "*" {
		match = "" // the same, and cheaper for the server
	}

	pageKeys := make([]string, 0, wantedKeys)
	seenKeys := map[string]bool{} // SCAN may return a key more than once
	batchSize := min(wantedKeys, scanBatchSize)
	for call := 0; call < min(maxScannedKeys/batchSize, maxScanCalls); call++ {
		scannedKeys, nextCursor, err := source.redisClient.Scan(ctx, cursor, match, int64(batchSize)).Result()
		if err != nil {
			return core.KeyPage{}, err
		}
		for _, key := range scannedKeys {
			if !seenKeys[key] {
				seenKeys[key] = true
				pageKeys = append(pageKeys, key)
			}
		}
		cursor = nextCursor
		if cursor == 0 || len(pageKeys) >= wantedKeys {
			break
		}
	}

	keyInfos, err := source.describeKeys(ctx, pageKeys)
	if err != nil {
		return core.KeyPage{}, err
	}
	return core.KeyPage{Keys: keyInfos, Cursor: strconv.FormatUint(cursor, 10), Done: cursor == 0}, nil
}

// describeKeys fetches TYPE and PTTL of every key in one pipeline.
func (source *Source) describeKeys(ctx context.Context, keys []string) ([]core.KeyInfo, error) {
	keyInfos := make([]core.KeyInfo, 0, len(keys))
	if len(keys) == 0 {
		return keyInfos, nil
	}
	typeCommands := make([]*redis.StatusCmd, len(keys))
	ttlCommands := make([]*redis.Cmd, len(keys))
	_, err := source.redisClient.Pipelined(ctx, func(pipeline redis.Pipeliner) error {
		for index, key := range keys {
			typeCommands[index] = pipeline.Type(ctx, key)
			ttlCommands[index] = pipeline.Do(ctx, "PTTL", key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for index, key := range keys {
		ttlMs, ttlErr := ttlCommands[index].Int64()
		if ttlErr != nil {
			ttlMs = -1
		}
		keyType := typeCommands[index].Val()
		if keyType == "none" {
			continue // expired or deleted between SCAN and TYPE: not a key any more
		}
		keyInfos = append(keyInfos, core.KeyInfo{Key: displayText(key), Type: keyType, TTLMs: ttlMs})
	}
	return keyInfos, nil
}

// parseCursor reads a SCAN/HSCAN cursor ("" = 0), an unsigned 64-bit number.
func parseCursor(cursorText string) (uint64, error) {
	if cursorText == "" {
		return 0, nil
	}
	cursor, err := strconv.ParseUint(cursorText, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: cursor %q is not a number", core.ErrInvalidKeyValueRequest, cursorText)
	}
	return cursor, nil
}

// KeyDetail describes one key. MEMORY USAGE and OBJECT ENCODING are left out when the server refuses them.
func (source *Source) KeyDetail(ctx context.Context, key string) (core.KeyDetail, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()

	var (
		typeCommand     *redis.StatusCmd
		ttlCommand      *redis.Cmd
		memoryCommand   *redis.Cmd
		encodingCommand *redis.Cmd
	)
	_, _ = source.redisClient.Pipelined(ctx, func(pipeline redis.Pipeliner) error {
		typeCommand = pipeline.Type(ctx, key)
		ttlCommand = pipeline.Do(ctx, "PTTL", key)
		memoryCommand = pipeline.Do(ctx, "MEMORY", "USAGE", key)
		encodingCommand = pipeline.Do(ctx, "OBJECT", "ENCODING", key)
		return nil
	})
	if err := typeCommand.Err(); err != nil {
		return core.KeyDetail{}, err
	}
	keyType := typeCommand.Val()
	if keyType == "none" {
		return core.KeyDetail{}, core.ErrKeyNotFound
	}
	detail := core.KeyDetail{Key: displayText(key), Type: keyType, TTLMs: -1}
	if ttlMs, err := ttlCommand.Int64(); err == nil {
		detail.TTLMs = ttlMs
	}
	if memoryBytes, err := memoryCommand.Int64(); err == nil {
		detail.MemoryBytes = &memoryBytes
	}
	if encoding, err := encodingCommand.Text(); err == nil {
		detail.Encoding = encoding
	}
	length, err := source.keyLength(ctx, key, keyType)
	if err != nil {
		return core.KeyDetail{}, err
	}
	detail.Length = length
	return detail, nil
}

// keyLength is STRLEN / HLEN / LLEN / SCARD / ZCARD / XLEN; 0 for other types.
func (source *Source) keyLength(ctx context.Context, key string, keyType string) (int64, error) {
	var lengthCommand *redis.IntCmd
	switch keyType {
	case "string":
		lengthCommand = source.redisClient.StrLen(ctx, key)
	case "hash":
		lengthCommand = source.redisClient.HLen(ctx, key)
	case "list":
		lengthCommand = source.redisClient.LLen(ctx, key)
	case "set":
		lengthCommand = source.redisClient.SCard(ctx, key)
	case "zset":
		lengthCommand = source.redisClient.ZCard(ctx, key)
	case "stream":
		lengthCommand = source.redisClient.XLen(ctx, key)
	default:
		return 0, nil
	}
	return lengthCommand.Result()
}
