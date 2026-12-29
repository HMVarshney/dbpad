package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"dbpad/internal/core"
)

type fakeFiles struct{ core.FileSource }

type fakeFileProvider struct{}

func (fakeFileProvider) FileSource(context.Context, string) (core.FileSource, error) {
	return fakeFiles{}, nil
}

func (fakeFiles) ReadFile(_ context.Context, path string) (core.FileContent, error) {
	if path != "logs/empty.txt" {
		return core.FileContent{}, errors.New("this is not a text file")
	}
	text := ""
	return core.FileContent{Path: path, Kind: core.ContentText, Text: &text}, nil
}

func TestFileContent(t *testing.T) {
	handler := New(Config{
		Files:        fakeFileProvider{},
		ListProfiles: func() []core.Profile { return nil },
		ProfileByID: func(profileID string) (core.Profile, bool) {
			return core.Profile{ID: profileID, Kind: core.KindS3}, profileID == "s1"
		},
	})
	response := send(handler, "GET", "/api/profiles/s1/files/content?path=logs%2Fempty.txt", "", nil)
	var content map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil || response.Code != http.StatusOK {
		t.Fatalf("status %d, %v: %s", response.Code, err, response.Body.String())
	}
	// an empty file still has its text
	if text, found := content["text"]; !found || text != "" || content["kind"] != "text" || content["truncated"] != false {
		t.Errorf("content: %v", content)
	}
	if response := send(handler, "GET", "/api/profiles/s1/files/content?path=a.bin", "", nil); response.Code != http.StatusBadGateway {
		t.Errorf("an unreadable file: %d %s", response.Code, response.Body.String())
	}
	if response := send(handler, "GET", "/api/profiles/other/files/content?path=a", "", nil); response.Code != http.StatusNotFound {
		t.Errorf("unknown profile: %d", response.Code)
	}
}
