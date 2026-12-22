package main

import (
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dbpad/internal/server"
)

// themeMenu is View > Theme. The page owns the setting (it also has a menu in
// the sidebar): a click only asks the page to change it, and the page reports
// the mode in force, which moves the check mark.
type themeMenu struct {
	itemsByMode map[server.ThemeMode]*application.MenuItem
}

var themeMenuEntries = []struct {
	mode  server.ThemeMode
	label string
}{
	{server.ThemeModeSystem, "Follow System"},
	{server.ThemeModeLight, "Light"},
	{server.ThemeModeDark, "Dark"},
}

// newApplicationMenu is the standard menu bar plus View > Theme. Call it after
// application.New: the standard menu reads the app's name.
func newApplicationMenu(chooseTheme func(mode server.ThemeMode)) (*application.Menu, *themeMenu) {
	menuBar := application.DefaultApplicationMenu()
	theme := &themeMenu{itemsByMode: map[server.ThemeMode]*application.MenuItem{}}
	viewItem := menuBar.FindByLabel("View")
	if viewItem == nil || viewItem.GetSubmenu() == nil {
		return menuBar, theme
	}
	viewMenu := viewItem.GetSubmenu()
	viewMenu.AddSeparator()
	themeSubmenu := viewMenu.AddSubmenu("Theme")
	for _, entry := range themeMenuEntries {
		theme.itemsByMode[entry.mode] = themeSubmenu.AddRadio(entry.label, entry.mode == server.ThemeModeSystem).
			OnClick(func(*application.Context) { chooseTheme(entry.mode) })
	}
	return menuBar, theme
}

func (menu *themeMenu) setMode(mode server.ThemeMode) {
	if item := menu.itemsByMode[mode]; item != nil {
		application.InvokeSync(func() { item.SetChecked(true) })
	}
}

// chooseThemeScript calls the function web/src/state/theme.ts puts on window.
func chooseThemeScript(mode server.ThemeMode) string {
	return fmt.Sprintf("window.dbpadSetThemeMode?.(%q)", mode)
}
