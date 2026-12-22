package pg

import (
	"fmt"
	"strconv"
	"strings"

	"dbpad/internal/sqlsplit"
)

// BindNamedParameters rewrites :name placeholders to $n and returns the
// argument list in order. A name used twice reuses its $n. Values are bound
// by the server, never interpolated.
func BindNamedParameters(statement string, values map[string]any) (string, []any, error) {
	parameters := sqlsplit.Parameters(statement, sqlsplit.Postgres)
	if len(parameters) == 0 {
		return statement, nil, nil
	}
	var rewritten strings.Builder
	positionByName := map[string]int{}
	var arguments []any
	previousEnd := 0
	for _, parameter := range parameters {
		value, provided := values[parameter.Name]
		if !provided {
			return "", nil, fmt.Errorf("no value for parameter :%s", parameter.Name)
		}
		position, seen := positionByName[parameter.Name]
		if !seen {
			arguments = append(arguments, value)
			position = len(arguments)
			positionByName[parameter.Name] = position
		}
		rewritten.WriteString(statement[previousEnd:parameter.Start])
		rewritten.WriteString("$" + strconv.Itoa(position))
		previousEnd = parameter.End
	}
	rewritten.WriteString(statement[previousEnd:])
	return rewritten.String(), arguments, nil
}
