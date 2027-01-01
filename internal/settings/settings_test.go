package settings

import (
	"path/filepath"
	"testing"
)

func TestAIAccessIsOffUntilSetAndKeepsOtherSettings(t *testing.T) {
	binaryDirectory := t.TempDir()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	settingsStore := NewStore(path)
	if current, err := settingsStore.Get(); err != nil || current.AllowsAI("example") {
		t.Fatalf("default: %+v %v", current, err)
	}
	for _, step := range []func() error{
		func() error { return settingsStore.SetPostgresBinDir(binaryDirectory) },
		func() error { return settingsStore.SetAIAccess("example", true) },
		func() error { return settingsStore.SetAIAccess("example", true) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	current, err := NewStore(path).Get()
	if err != nil || !current.AllowsAI("example") || current.AllowsAI("other") || len(current.AIAccess) != 1 || current.PostgresBinDir != binaryDirectory {
		t.Fatalf("after turning on: %+v %v", current, err)
	}
	if err := settingsStore.SetAIAccess("example", false); err != nil {
		t.Fatal(err)
	}
	if current, err := settingsStore.Get(); err != nil || current.AllowsAI("example") {
		t.Fatalf("after turning off: %+v %v", current, err)
	}
}
