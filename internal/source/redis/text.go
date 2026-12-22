package redissource

import "dbpad/internal/core"

// displayText makes raw bytes safe for JSON: invalid UTF-8 becomes "\x" hex, like query values.
func displayText(rawText string) string {
	return core.NormalizeValue(rawText).(string)
}
