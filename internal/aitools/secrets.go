package aitools

import (
	"errors"
	"strings"

	"dbpad/internal/core"
)

var errSecretRefused = errors.New("AI tools may not read this password")

// allowedSecrets is all that AI tools can read of the keychain, which also holds the main users' passwords and the API
// keys of the chat: for connections with AI access on, the read-only user's password, or the connection's own where it
// has no read-only user and is not production.
type allowedSecrets struct {
	keychain core.SecretStore
	registry ProfileRegistry
	settings SettingsReader
}

func (secretStore allowedSecrets) Password(secretID string) (string, error) {
	currentSettings, err := secretStore.settings.Get()
	if err != nil {
		return "", err
	}
	for _, profile := range secretStore.registry.List() {
		allowedID := profile.ID
		if profile.ReadOnlyUser != "" {
			allowedID = core.ReadOnlyUserSecretID(profile.ID)
		}
		// a connection file could name a profile like the entry of an API key
		if secretID != allowedID || strings.HasPrefix(profile.ID, "ai:") || lacksReadOnlyUser(profile) || !currentSettings.AllowsAI(profile.ID) {
			continue
		}
		return secretStore.keychain.Password(secretID)
	}
	return "", errSecretRefused
}
