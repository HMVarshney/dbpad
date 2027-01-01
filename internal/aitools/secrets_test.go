package aitools

import (
	"errors"
	"path/filepath"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/settings"
)

type listedProfiles []core.Profile

func (listed listedProfiles) Reload() error        { return nil }
func (listed listedProfiles) List() []core.Profile { return listed }
func (listed listedProfiles) ByID(profileID string) (core.Profile, bool) {
	for _, profile := range listed {
		if profile.ID == profileID {
			return profile, true
		}
	}
	return core.Profile{}, false
}

// recordingKeychain holds something under every name and keeps what was asked for.
type recordingKeychain struct{ asked []string }

func (keychain *recordingKeychain) Password(secretID string) (string, error) {
	keychain.asked = append(keychain.asked, secretID)
	return "secret of " + secretID, nil
}

func TestOnlySecretsForAICanBeRead(t *testing.T) {
	settingsStore := settings.NewStore(filepath.Join(t.TempDir(), "settings.yaml"))
	for _, profileID := range []string{"prod", "prod-without-reader", "local", "dev", "ai:anthropic-api-key"} {
		if err := settingsStore.SetAIAccess(profileID, true); err != nil {
			t.Fatal(err)
		}
	}
	keychain := &recordingKeychain{}
	service := New(Config{Passwords: keychain, Settings: settingsStore, Registry: listedProfiles{
		{ID: "prod", Prod: true, ReadOnlyUser: "reader"}, {ID: "prod-without-reader", Prod: true}, {ID: "local"},
		{ID: "dev", ReadOnlyUser: "reader"}, {ID: "closed", ReadOnlyUser: "reader"}, {ID: "ai:anthropic-api-key"},
	}})
	defer service.Close()
	for _, secretID := range []string{"prod", "prod-without-reader", "dev", "closed", "closed:read-only", "local:read-only", "unknown", "ai:anthropic-api-key", "ai:openai-api-key", ""} {
		if password, err := service.config.Passwords.Password(secretID); !errors.Is(err, errSecretRefused) || password != "" {
			t.Errorf("%q: %q %v", secretID, password, err)
		}
	}
	if len(keychain.asked) != 0 {
		t.Errorf("the keychain was asked for %q", keychain.asked)
	}
	for _, secretID := range []string{"prod:read-only", "dev:read-only", "local"} {
		if password, err := service.config.Passwords.Password(secretID); err != nil || password != "secret of "+secretID {
			t.Errorf("%q: %q %v", secretID, password, err)
		}
	}
	if err := settingsStore.SetAIAccess("dev", false); err != nil {
		t.Fatal(err)
	}
	if _, err := service.config.Passwords.Password("dev:read-only"); !errors.Is(err, errSecretRefused) {
		t.Errorf("after turning access off: %v", err)
	}
}
