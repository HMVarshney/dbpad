package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"unicode/utf16"
)

func decodeRecorder(t *testing.T, response *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
		t.Fatalf("decode %q: %v", response.Body.String(), err)
	}
}

func utf16Encode(text string) []uint16  { return utf16.Encode([]rune(text)) }
func utf16Decode(units []uint16) []rune { return utf16.Decode(units) }

func writeTestFile(path string, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
