package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dbpad/internal/server"
)

func TestViewMenuHasThemeChoices(t *testing.T) {
	application.New(application.Options{Name: "dbpad"})
	menuBar, theme := newApplicationMenu(func(server.ThemeMode) {})
	viewItem := menuBar.FindByLabel("View")
	if viewItem == nil || viewItem.GetSubmenu().FindByLabel("Theme") == nil {
		t.Fatal("View > Theme is missing")
	}
	for _, entry := range themeMenuEntries {
		if theme.itemsByMode[entry.mode] == nil {
			t.Errorf("no menu item for %q", entry.mode)
		}
	}
}
