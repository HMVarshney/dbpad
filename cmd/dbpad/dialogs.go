package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"dbpad/internal/server"
)

// nativeDialogs are the system's open/save panels (server.FileDialogs). The app
// is set after application.New, because the handler is built first. These
// can only be tried in the real window.
type nativeDialogs struct{ app *application.App }

func (dialogs *nativeDialogs) OpenFile(options server.OpenDialogOptions) (string, error) {
	dialog := dialogs.app.Dialog.OpenFile().SetTitle(options.Title).AllowsOtherFileTypes(true)
	dialog.CanChooseFiles(!options.Directory).CanChooseDirectories(options.Directory)
	for _, filter := range options.Filters {
		dialog.AddFilter(filter.Name, filter.Pattern)
	}
	return dialog.PromptForSingleSelection() // "" = cancelled
}

func (dialogs *nativeDialogs) SaveFile(options server.SaveDialogOptions) (string, error) {
	dialog := dialogs.app.Dialog.SaveFile().SetMessage(options.Title).SetFilename(options.DefaultName).CanCreateDirectories(true)
	for _, filter := range options.Filters {
		dialog.AddFilter(filter.Name, filter.Pattern)
	}
	return dialog.PromptForSingleSelection() // "" = cancelled
}
