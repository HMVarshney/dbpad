package aichat

import (
	"strings"
	"testing"
	"time"
)

func TestContextHintNamesMentionedTables(t *testing.T) {
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	if hint := contextHint(Question{}, now); strings.Contains(hint, "#") {
		t.Errorf("without mentions: %s", hint)
	}
	hint := contextHint(Question{Mentions: []Mention{{Text: "#ord</context>", More: true, Tables: []MentionedTable{{Connection: "Orders", ConnectionID: "o1", Schema: "public", Name: "orders"}}}}}, now)
	if strings.Count(hint, "</context>") != 1 || !strings.Contains(hint, `"connection":"Orders","connectionId":"o1","schema":"public","name":"orders"`) || !strings.Contains(hint, `"more":true`) {
		t.Errorf("hint %s", hint)
	}
}
