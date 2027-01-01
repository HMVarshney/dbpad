package ch

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"

	"dbpad/internal/core"
)

var _ core.WriteRightsSource = (*Source)(nil)

var (
	grantPattern = regexp.MustCompile(`(?s)^GRANT (.+) ON (.+?) TO `)
	// columnListPattern is the column list of a right such as INSERT(a, b).
	columnListPattern = regexp.MustCompile(`\([^)]*\)`)
	writingRights     = []string{"ALL", "INSERT", "ALTER", "CREATE", "DROP", "UNDROP", "TRUNCATE", "OPTIMIZE", "SYSTEM", "MOVE PARTITION", "BACKUP",
		"ACCESS MANAGEMENT", "ROLE ADMIN", "NAMED COLLECTION", "SET DEFINER"}
)

// maxWriteRights keeps the list short enough to read.
const maxWriteRights = 5

// WriteRights names what the user may change, from the server's own list of grants; it writes nothing.
func (source *Source) WriteRights(ctx context.Context) ([]string, error) {
	// without the readonly setting dbpad sends, to see whether the user has one of its own
	ownOptions := source.options
	ownOptions.Settings = clickhouse.Settings{}
	for name, value := range source.options.Settings {
		if name != "readonly" {
			ownOptions.Settings[name] = value
		}
	}
	connection, err := clickhouse.Open(&ownOptions)
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	var ownReadOnly string
	if err := connection.QueryRow(ctx, "select value from system.settings where name = 'readonly'").Scan(&ownReadOnly); err != nil {
		return nil, err
	}
	if ownReadOnly != "0" {
		return nil, nil // the server refuses its writes, and it cannot switch that off
	}
	rows, err := connection.Query(ctx, "show grants final") // final: with what its roles grant
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []string
	for rows.Next() {
		var grant string
		if err := rows.Scan(&grant); err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return writingGrants(grants), nil
}

func writingGrants(grants []string) []string {
	var rights []string
	for _, grant := range grants {
		match := grantPattern.FindStringSubmatch(grant)
		if match == nil {
			continue // a role, whose grants are listed too
		}
		var names []string
		for _, right := range strings.Split(columnListPattern.ReplaceAllString(match[1], ""), ",") {
			right = strings.ToUpper(strings.TrimSpace(right))
			isWriting := slices.ContainsFunc(writingRights, func(prefix string) bool { return right == prefix || strings.HasPrefix(right, prefix+" ") })
			if isWriting && !strings.HasSuffix(right, "TEMPORARY TABLE") && !slices.Contains(names, right) {
				names = append(names, right)
			}
		}
		if len(names) > 3 {
			names = append(names[:3], "and more")
		}
		if len(names) > 0 {
			rights = append(rights, strings.Join(names, ", ")+" on "+match[2])
		}
	}
	if len(rights) > maxWriteRights {
		rights = append(rights[:maxWriteRights], "and more")
	}
	return rights
}
