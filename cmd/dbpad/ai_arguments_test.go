package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestAIArgumentsNameOnlyFilesThatAreNotTheDefault(t *testing.T) {
	if arguments := aiArguments("/data", "", "/data/profiles.yaml", "/data"); len(arguments) != 0 {
		t.Fatalf("defaults: %q", arguments)
	}
	relativePath, err := filepath.Abs("team.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wanted := []string{"-shared-profiles", relativePath, "-personal-profiles", "/other/profiles.yaml", "-data-dir", "/other"}
	if arguments := aiArguments("/data", "team.yaml", "/other/profiles.yaml", "/other"); !slices.Equal(arguments, wanted) {
		t.Fatalf("got %q, want %q", arguments, wanted)
	}
}
