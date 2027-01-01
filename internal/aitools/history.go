package aitools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

const (
	defaultHistoryRuns = 50
	maxHistoryRuns     = 200
)

// mayHoldSecret matches statements that could contain a password or key. It rather leaves out too many: what an AI tool
// reads goes to its provider. It looks for words that set a credential and for functions that take one as an argument.
var mayHoldSecret = regexp.MustCompile(`(?i)password|passwd|\bpwd\b|passphrase|identified|secret|credential|access_?key|api_?key|private_?key|token|` +
	`requirepass|masterauth|\bauth\b|\bacl\b|bearer|://[^/\s'"]*:[^/\s'"]*@|` +
	`\b(?:s3\w*|gcs|oss|cosn|azureBlobStorage\w*|iceberg\w*|deltaLake\w*|hudi\w*|remote|remoteSecure|mysql|postgresql|mongodb|redis|dblink\w*|encrypt|decrypt|aes_\w+|pgp_sym_\w+|hmac)` +
	"[`\"]?" + `\s*\(`)

// HistoryInput narrows the history.
type HistoryInput struct {
	Connection string `json:"connection,omitempty" jsonschema:"connection ID or name from list_connections; empty = all of them"`
	Search     string `json:"search,omitempty" jsonschema:"only statements that contain this text, such as a table name; upper and lower case are the same"`
	Since      string `json:"since,omitempty" jsonschema:"only runs from this day or time on: 2026-01-31 or 2026-01-31T15:04:05Z"`
	RanBy      string `json:"ranBy,omitempty" jsonschema:"user = statements run in the app, ai = runs of AI tools; empty = both"`
	OnlyFailed bool   `json:"onlyFailed,omitempty" jsonschema:"only runs that ended with an error"`
	Cursor     string `json:"cursor,omitempty" jsonschema:"next from the previous answer"`
	MaxRows    int    `json:"maxRows,omitempty" jsonschema:"most runs to return, 1 to 200; default 50"`
}

// History returns runs on the connections opened to AI tools, the newest first. Reading it is not recorded in it.
func (service *Service) History(ctx context.Context, input HistoryInput) (QueryResult, error) {
	startedAt := time.Now()
	filter, err := historyFilter(input)
	if err != nil {
		return QueryResult{}, err
	}
	profiles, err := service.historyProfiles(input.Connection)
	if err != nil {
		return QueryResult{}, err
	}
	connectionNames := map[string]string{}
	for _, profile := range profiles {
		connectionNames[profile.ID] = profile.Name
		filter.ProfileIDs = append(filter.ProfileIDs, profile.ID)
	}
	release, err := service.waitForSlot(ctx)
	if err != nil {
		return QueryResult{}, err
	}
	defer release()
	entries, err := service.config.History.FindHistory(ctx, filter)
	if err != nil {
		return QueryResult{}, fmt.Errorf("read the history: %w", err)
	}
	next := ""
	if len(entries) == filter.Limit {
		next = strconv.FormatInt(entries[len(entries)-1].ID, 10)
	}
	rows, rowIDs := [][]any{}, []int64{}
	for _, entry := range entries {
		if mayHoldSecret.MatchString(entry.Statement) || mayHoldSecret.MatchString(entry.ErrorMessage) {
			continue
		}
		rows = append(rows, []any{connectionNames[entry.ProfileID], entry.Database, entry.StartedAt.Format(time.RFC3339), entry.Statement,
			entry.DurationMs, entry.RowsReturned, entry.RowsAffected, entry.ErrorMessage, cmp.Or(entry.Origin, "user")})
		rowIDs = append(rowIDs, entry.ID)
	}
	columns := []core.Column{{Name: "connection", Type: "string"}, {Name: "database", Type: "string"}, {Name: "startedAt", Type: "time"}, {Name: "statement", Type: "string"},
		{Name: "durationMs", Type: "number"}, {Name: "rowsReturned", Type: "number"}, {Name: "rowsAffected", Type: "number"}, {Name: "error", Type: "string"}, {Name: "ranBy", Type: "string"}}
	result, err := service.page(columns, rows, next, "")
	if err != nil {
		return QueryResult{}, err
	}
	if fittingRows := len(result.Rows); fittingRows > 0 && fittingRows < len(rows) {
		// unlike a page of keys, the history can go on after any run
		result.Next, result.Incomplete = strconv.FormatInt(rowIDs[fittingRows-1], 10), "there is more: continue with next"
	}
	result.DurationMs = time.Since(startedAt).Milliseconds()
	return result, nil
}

func historyFilter(input HistoryInput) (store.HistoryFilter, error) {
	filter := store.HistoryFilter{SearchText: input.Search, OnlyFailed: input.OnlyFailed,
		Limit: min(cmp.Or(max(input.MaxRows, 0), defaultHistoryRuns), maxHistoryRuns)}
	switch input.RanBy {
	case "":
	case "user":
		filter.Origins = []string{""}
	case store.OriginAI:
		filter.Origins = []string{store.OriginAI}
	default:
		return store.HistoryFilter{}, errors.New("ranBy is user, ai or empty")
	}
	if input.Since != "" {
		since, err := time.ParseInLocation(time.DateOnly, input.Since, time.Local)
		if err != nil {
			if since, err = time.Parse(time.RFC3339, input.Since); err != nil {
				return store.HistoryFilter{}, errors.New("since is a day (2026-01-31) or a time (2026-01-31T15:04:05Z)")
			}
		}
		filter.Since = since
	}
	if input.Cursor != "" {
		beforeID, err := strconv.ParseInt(input.Cursor, 10, 64)
		if err != nil || beforeID <= 0 {
			return store.HistoryFilter{}, errors.New("cursor is the next of an earlier answer")
		}
		filter.BeforeID = beforeID
	}
	return filter, nil
}

// historyProfiles returns the named connection, or all that AI tools may use now.
func (service *Service) historyProfiles(connection string) ([]core.Profile, error) {
	service.accessMutex.Lock()
	defer service.accessMutex.Unlock()
	openedProfiles, err := service.openedProfiles()
	if err != nil {
		return nil, err
	}
	if connection != "" {
		chosenProfile, found := findProfile(openedProfiles, connection)
		if !found {
			return nil, ErrAccessOff
		}
		if lacksReadOnlyUser(chosenProfile) {
			return nil, errNeedsReadOnlyUser
		}
		return []core.Profile{chosenProfile}, nil
	}
	usableProfiles := []core.Profile{}
	for _, profile := range openedProfiles {
		if !lacksReadOnlyUser(profile) {
			usableProfiles = append(usableProfiles, profile)
		}
	}
	return usableProfiles, nil
}
