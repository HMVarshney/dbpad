// Package secrets stores profile passwords in the OS keychain (macOS
// Keychain, Windows Credential Manager, Secret Service on Linux).
package secrets

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// keychainService is the service name entries are stored under.
const keychainService = "dbpad"

// Keychain implements core.SecretStore.
type Keychain struct{}

// Password returns the stored password for a profile, or "" when none is set.
func (Keychain) Password(profileID string) (string, error) {
	password, err := keyring.Get(keychainService, profileID)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return password, err
}

// SetPassword stores (or replaces) a profile's password.
func (Keychain) SetPassword(profileID string, password string) error {
	return keyring.Set(keychainService, profileID, password)
}

// DeletePassword removes a profile's password; a missing entry is not an error.
func (Keychain) DeletePassword(profileID string) error {
	err := keyring.Delete(keychainService, profileID)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
