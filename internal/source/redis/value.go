package redissource

import (
	"context"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	"dbpad/internal/core"
)

const (
	defaultValuePageCount = 500
	maxValuePageCount     = 5000
	// maxStringBytes is how much of a string value is returned (1 MiB).
	maxStringBytes = 1 << 20
	// maxEmptyScanCalls bounds HSCAN/SSCAN calls that return nothing but a non-zero cursor.
	maxEmptyScanCalls = 50
)

// ValuePage returns one page of a key's content by type (see docs/api.md).
func (source *Source) ValuePage(ctx context.Context, request core.ValuePageRequest) (core.ValuePage, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()

	count := request.Count
	if count <= 0 {
		count = defaultValuePageCount
	}
	count = min(count, maxValuePageCount)

	keyType, err := source.redisClient.Type(ctx, request.Key).Result()
	if err != nil {
		return core.ValuePage{}, err
	}
	switch keyType {
	case "none":
		return core.ValuePage{}, core.ErrKeyNotFound
	case "string":
		return source.stringPage(ctx, request.Key)
	case "hash":
		return source.hashPage(ctx, request, count)
	case "list":
		return source.listPage(ctx, request, count)
	case "set":
		return source.setPage(ctx, request, count)
	case "zset":
		return source.sortedSetPage(ctx, request, count)
	case "stream":
		return source.streamPage(ctx, request, count)
	}
	return core.ValuePage{Type: keyType, Columns: []core.Column{}, Rows: [][]any{}}, nil
}

func (source *Source) stringPage(ctx context.Context, key string) (core.ValuePage, error) {
	page := core.ValuePage{Type: "string", Columns: []core.Column{{Name: "value", Type: "string"}}}
	length, err := source.redisClient.StrLen(ctx, key).Result()
	if err != nil {
		return core.ValuePage{}, err
	}
	var value string
	if length > maxStringBytes {
		value, err = source.redisClient.GetRange(ctx, key, 0, maxStringBytes-1).Result()
		page.Truncated = true
		value = trimIncompleteRune(value)
	} else {
		value, err = source.redisClient.Get(ctx, key).Result()
	}
	if err == redis.Nil {
		return core.ValuePage{}, core.ErrKeyNotFound // deleted between the calls
	}
	if err != nil {
		return core.ValuePage{}, err
	}
	page.Rows = [][]any{{core.NormalizeValue(value)}}
	return page, nil
}

// trimIncompleteRune drops a UTF-8 sequence cut in the middle by the 1 MiB limit, so that
// an otherwise valid text is not shown as hex because of its last bytes.
func trimIncompleteRune(truncatedValue string) string {
	for trimmed := 0; trimmed < utf8.UTFMax && trimmed < len(truncatedValue); trimmed++ {
		candidate := truncatedValue[:len(truncatedValue)-trimmed]
		if utf8.ValidString(candidate) {
			return candidate
		}
	}
	return truncatedValue
}

func (source *Source) hashPage(ctx context.Context, request core.ValuePageRequest, count int) (core.ValuePage, error) {
	page := core.ValuePage{Type: "hash", Columns: []core.Column{{Name: "field", Type: "string"}, {Name: "value", Type: "string"}}, Rows: [][]any{}}
	cursor, err := parseCursor(request.Cursor)
	if err != nil {
		return core.ValuePage{}, err
	}
	for call := 0; call < maxEmptyScanCalls; call++ {
		flatPairs, nextCursor, err := source.redisClient.HScan(ctx, request.Key, cursor, request.Match, int64(count)).Result()
		if err != nil {
			return core.ValuePage{}, err
		}
		for index := 0; index+1 < len(flatPairs); index += 2 {
			page.Rows = append(page.Rows, []any{core.NormalizeValue(flatPairs[index]), core.NormalizeValue(flatPairs[index+1])})
		}
		cursor = nextCursor
		if cursor == 0 || len(page.Rows) > 0 {
			break
		}
	}
	page.Next = nextScanCursor(cursor)
	return page, nil
}

func (source *Source) setPage(ctx context.Context, request core.ValuePageRequest, count int) (core.ValuePage, error) {
	page := core.ValuePage{Type: "set", Columns: []core.Column{{Name: "member", Type: "string"}}, Rows: [][]any{}}
	cursor, err := parseCursor(request.Cursor)
	if err != nil {
		return core.ValuePage{}, err
	}
	for call := 0; call < maxEmptyScanCalls; call++ {
		members, nextCursor, err := source.redisClient.SScan(ctx, request.Key, cursor, request.Match, int64(count)).Result()
		if err != nil {
			return core.ValuePage{}, err
		}
		for _, member := range members {
			page.Rows = append(page.Rows, []any{core.NormalizeValue(member)})
		}
		cursor = nextCursor
		if cursor == 0 || len(page.Rows) > 0 {
			break
		}
	}
	page.Next = nextScanCursor(cursor)
	return page, nil
}

func nextScanCursor(cursor uint64) string {
	if cursor == 0 {
		return ""
	}
	return strconv.FormatUint(cursor, 10)
}

// parseOffset reads the rank/offset cursor of lists and sorted sets.
func parseOffset(cursorText string) (int64, error) {
	if cursorText == "" {
		return 0, nil
	}
	offset, err := strconv.ParseInt(cursorText, 10, 64)
	if err != nil || offset < 0 {
		return 0, fmt.Errorf("%w: cursor %q is not an offset", core.ErrInvalidKeyValueRequest, cursorText)
	}
	return offset, nil
}

func (source *Source) listPage(ctx context.Context, request core.ValuePageRequest, count int) (core.ValuePage, error) {
	page := core.ValuePage{Type: "list", Columns: []core.Column{{Name: "index", Type: "number"}, {Name: "value", Type: "string"}}, Rows: [][]any{}}
	offset, err := parseOffset(request.Cursor)
	if err != nil {
		return core.ValuePage{}, err
	}
	elements, err := source.redisClient.LRange(ctx, request.Key, offset, offset+int64(count)-1).Result()
	if err != nil {
		return core.ValuePage{}, err
	}
	for position, element := range elements {
		page.Rows = append(page.Rows, []any{offset + int64(position), core.NormalizeValue(element)})
	}
	length, err := source.redisClient.LLen(ctx, request.Key).Result()
	if err != nil {
		return core.ValuePage{}, err
	}
	if offset+int64(len(elements)) < length && len(elements) > 0 {
		page.Next = strconv.FormatInt(offset+int64(len(elements)), 10)
	}
	return page, nil
}

// sortedSetPage pages by rank; request.Match is ignored (ZRANGE has no pattern).
func (source *Source) sortedSetPage(ctx context.Context, request core.ValuePageRequest, count int) (core.ValuePage, error) {
	page := core.ValuePage{Type: "zset", Columns: []core.Column{{Name: "member", Type: "string"}, {Name: "score", Type: "number"}}, Rows: [][]any{}}
	offset, err := parseOffset(request.Cursor)
	if err != nil {
		return core.ValuePage{}, err
	}
	members, err := source.redisClient.ZRangeWithScores(ctx, request.Key, offset, offset+int64(count)-1).Result()
	if err != nil {
		return core.ValuePage{}, err
	}
	for _, member := range members {
		page.Rows = append(page.Rows, []any{core.NormalizeValue(member.Member), core.NormalizeValue(member.Score)})
	}
	cardinality, err := source.redisClient.ZCard(ctx, request.Key).Result()
	if err != nil {
		return core.ValuePage{}, err
	}
	if offset+int64(len(members)) < cardinality && len(members) > 0 {
		page.Next = strconv.FormatInt(offset+int64(len(members)), 10)
	}
	return page, nil
}

// streamPage returns entries newest first. The cursor is the ID of the last entry of the previous page;
// the next page starts after it (an exclusive range, Redis 6.2+). Columns are "id" plus the field names of the
// page in first-seen order; an entry without a field has null there.
func (source *Source) streamPage(ctx context.Context, request core.ValuePageRequest, count int) (core.ValuePage, error) {
	rangeEnd := "+"
	if request.Cursor != "" {
		rangeEnd = "(" + request.Cursor
	}
	// Raw reply (RESP2 arrays) keeps the field order of each entry, which go-redis's XMessage map loses.
	rawEntries, err := source.redisClient.Do(ctx, "XREVRANGE", request.Key, rangeEnd, "-", "COUNT", count+1).Slice()
	if err != nil {
		return core.ValuePage{}, err
	}
	hasMore := len(rawEntries) > count
	if hasMore {
		rawEntries = rawEntries[:count]
	}
	fieldNames := []string{}
	fieldPosition := map[string]int{}
	type streamEntry struct {
		id     string
		values map[string]string
	}
	entries := make([]streamEntry, 0, len(rawEntries))
	for _, rawEntry := range rawEntries {
		entryParts, isArray := rawEntry.([]any)
		if !isArray || len(entryParts) != 2 {
			return core.ValuePage{}, fmt.Errorf("unexpected stream entry reply %v", rawEntry)
		}
		entryID, _ := entryParts[0].(string)
		fieldsAndValues, _ := entryParts[1].([]any)
		entry := streamEntry{id: entryID, values: map[string]string{}}
		for index := 0; index+1 < len(fieldsAndValues); index += 2 {
			fieldName, _ := fieldsAndValues[index].(string)
			fieldValue, _ := fieldsAndValues[index+1].(string)
			if _, known := fieldPosition[fieldName]; !known {
				fieldPosition[fieldName] = len(fieldNames)
				fieldNames = append(fieldNames, fieldName)
			}
			entry.values[fieldName] = fieldValue
		}
		entries = append(entries, entry)
	}
	page := core.ValuePage{Type: "stream", Columns: []core.Column{{Name: "id", Type: "string"}}, Rows: make([][]any, 0, len(entries))}
	for _, fieldName := range fieldNames {
		page.Columns = append(page.Columns, core.Column{Name: displayText(fieldName), Type: "string"})
	}
	for _, entry := range entries {
		row := make([]any, 0, len(fieldNames)+1)
		row = append(row, core.NormalizeValue(entry.id))
		for _, fieldName := range fieldNames {
			if fieldValue, present := entry.values[fieldName]; present {
				row = append(row, core.NormalizeValue(fieldValue))
			} else {
				row = append(row, nil)
			}
		}
		page.Rows = append(page.Rows, row)
	}
	if hasMore && len(entries) > 0 {
		page.Next = entries[len(entries)-1].id
	}
	return page, nil
}
