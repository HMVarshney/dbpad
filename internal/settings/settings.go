// Package settings stores dbpad's small user-editable settings in
// settings.yaml (next to the personal profiles).
package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// Settings is the content of settings.yaml.
type Settings struct {
	// PostgresBinDir is a folder holding psql, pg_restore and pg_dump; it
	// wins over every automatically found location.
	PostgresBinDir string `yaml:"postgres_bin_dir,omitempty" json:"postgresBinDir"`
}

// Store reads and atomically rewrites the settings file.
type Store struct {
	path  string
	mutex sync.Mutex
}

// NewStore returns a store for the file at path (it need not exist yet).
func NewStore(path string) *Store { return &Store{path: path} }

// Get returns the current settings; a missing file means defaults.
func (store *Store) Get() (Settings, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return store.load()
}

func (store *Store) load() (Settings, error) {
	var current Settings
	content, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return current, nil
	}
	if err != nil {
		return current, err
	}
	if err := yaml.Unmarshal(content, &current); err != nil {
		return current, fmt.Errorf("%s: %w", store.path, err)
	}
	return current, nil
}

// SetPostgresBinDir validates and saves the binaries folder ("" clears it).
func (store *Store) SetPostgresBinDir(directory string) error {
	if directory != "" {
		info, err := os.Stat(directory)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("%q is not a folder", directory)
		}
	}
	store.mutex.Lock()
	defer store.mutex.Unlock()
	current, err := store.load()
	if err != nil {
		return err
	}
	current.PostgresBinDir = directory
	content, err := yaml.Marshal(current)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(store.path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(store.path), "settings-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), store.path)
}
