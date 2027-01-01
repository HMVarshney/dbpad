package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/settings"
)

func TestMentionsNameOnlyConnectionsOpenedToAI(t *testing.T) {
	settingsStore := settings.NewStore(filepath.Join(t.TempDir(), "settings.yaml"))
	if err := settingsStore.SetAIAccess("open", true); err != nil {
		t.Fatal(err)
	}
	apiServer := &server{config: Config{Settings: settingsStore, ProfileByID: func(profileID string) (core.Profile, bool) {
		return core.Profile{ID: profileID, Name: "Name of " + profileID}, profileID != "gone"
	}}}
	var requested []chatMention
	body := `[{"text":"#orders","more":false,"tables":[{"profileId":"closed","database":"a","name":"secret"},{"profileId":"gone","name":"lost"},{"profileId":"open","database":"a","schema":"public","name":"orders"}]}]`
	if err := json.Unmarshal([]byte(body), &requested); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%+v", apiServer.allowedMentions(requested)); strings.Contains(got, "secret") || strings.Contains(got, "lost") || !strings.Contains(got, "Connection:Name of open ConnectionID:open Database:a Schema:public Name:orders") {
		t.Errorf("mentions %s", got)
	}
	if got := apiServer.allowedMentions(make([]chatMention, 50)); len(got) != maxChatMentions {
		t.Errorf("%d mentions", len(got))
	}
}
