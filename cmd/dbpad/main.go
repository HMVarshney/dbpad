// Command dbpad is the dbpad desktop app (Wails, system WebKit).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dbpad/internal/consoles"
	"dbpad/internal/core"
	"dbpad/internal/jobs"
	"dbpad/internal/profiles"
	"dbpad/internal/secrets"
	"dbpad/internal/server"
	"dbpad/internal/settings"
	"dbpad/internal/source/ch"
	"dbpad/internal/source/pg"
	redissource "dbpad/internal/source/redis"
	"dbpad/internal/source/s3files"
	"dbpad/internal/store"
	"dbpad/web"
)

const exampleProfiles = `# dbpad personal profiles. Managed by dbpad: add connections in the app (New connection).
# Passwords are never stored here; they live in the system's keychain. Prod profiles default to read_only: true.
profiles:
  # - id: local-postgres
  #   name: Local Postgres
  #   kind: postgres
  #   host: 127.0.0.1
  #   port: 5432
  #   database: postgres
  #   user: postgres
  #   tls: false
  #
  # - id: local-clickhouse
  #   name: Local ClickHouse
  #   kind: clickhouse
  #   host: 127.0.0.1
  #   port: 8123
  #   protocol: http
  #   database: default
  #   user: default
  #   tls: false
  #   prod: false
`

func main() {
	if err := run(); err != nil {
		log.Fatalf("dbpad: %v", err)
	}
}

func run() error {
	configDirectory, err := os.UserConfigDir() // ~/Library/Application Support, or %AppData% on Windows
	if err != nil {
		return err
	}
	defaultDataDir := filepath.Join(configDirectory, "dbpad")
	sharedProfilesPath := flag.String("shared-profiles", os.Getenv("DBPAD_SHARED_PROFILES"), "shared team profiles YAML")
	personalProfilesPath := flag.String("personal-profiles", filepath.Join(defaultDataDir, "profiles.yaml"), "personal profiles YAML")
	dataDirectory := flag.String("data-dir", defaultDataDir, "directory for local state (history)")
	flag.Parse()

	if err := os.MkdirAll(*dataDirectory, 0o700); err != nil {
		return err
	}
	if err := logToFile(filepath.Join(*dataDirectory, "dbpad.log")); err != nil {
		log.Printf("dbpad: no log file: %v", err)
	}
	if err := ensurePersonalProfiles(*personalProfilesPath); err != nil {
		return err
	}
	profileRegistry, err := profiles.NewRegistry(*sharedProfilesPath, *personalProfilesPath)
	if err != nil {
		return err
	}

	historyStore, err := store.Open(filepath.Join(*dataDirectory, "dbpad.db"))
	if err != nil {
		return err
	}
	defer historyStore.Close()

	consoleStore, err := consoles.NewStore(*dataDirectory)
	if err != nil {
		return err
	}
	// housekeeping of dbpad's own trash folder (not a metadata refresh)
	if _, err := consoleStore.PruneTrash(consoles.TrashRetention); err != nil {
		log.Printf("dbpad: pruning the console trash: %v", err)
	}

	passwordStore := secrets.Keychain{}
	openers := map[core.Kind]core.Opener{core.KindPostgres: pg.Open, core.KindClickHouse: ch.Open, core.KindRedis: redissource.Open, core.KindS3: s3files.Open}
	manager := core.NewManager(openers, passwordStore, profileRegistry.ByID)
	manager.SetMetadataStore(historyStore) // explorer: cached listings and name index (never refreshed automatically)

	// The webview's requests go straight to this handler inside the process;
	// there is no network listener.
	dialogs := &nativeDialogs{}
	jobRegistry := jobs.NewRegistry()
	var mainWindow *application.WebviewWindow
	var viewThemeMenu *themeMenu
	appHandler := server.New(server.Config{
		SetWindowTheme: func(theme server.WindowTheme, mode server.ThemeMode) {
			if mainWindow != nil {
				viewThemeMenu.setMode(mode)
				mainWindow.SetBackgroundColour(titleBarColour(theme))
			}
		},
		// WebView2 gets a response only once it is complete: streams go out in rounds
		BufferedResponses: runtime.GOOS == "windows",
		Settings:          settings.NewStore(filepath.Join(*dataDirectory, "settings.yaml")),
		Dialogs:           dialogs,
		SetClipboard:      func(text string) bool { return dialogs.app.Clipboard.SetText(text) },
		Jobs:              jobRegistry,
		Runner:            manager,
		Schemas:           manager,
		KeyValues:         manager,
		Files:             manager,
		ListProfiles:      profileRegistry.List,
		ProfileByID:       profileRegistry.ByID,
		Registry:          profileRegistry,
		Openers:           openers,
		Passwords:         passwordStore,
		History:           historyStore,
		Consoles:          consoleStore,
		StaticFiles:       web.Dist(),
	})

	app := application.New(application.Options{
		Name:        "dbpad",
		Description: "Postgres, ClickHouse and Redis client",
		Assets:      application.AssetOptions{Handler: appHandler, DisableLogging: true},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		// One dbpad per data directory: a second launch (Dock, Spotlight, another copy of the .app) hands over to
		// the running one, which brings its window forward. Two instances would write the same consoles and history.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceID(*dataDirectory),
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if mainWindow == nil {
					return
				}
				mainWindow.UnMinimise()
				mainWindow.Show()
				mainWindow.Focus()
			},
		},
		OnShutdown: func() {
			jobRegistry.Shutdown(8 * time.Second) // kills psql / pg_dump children (SIGINT, then SIGKILL)
			manager.CloseAll()
		},
	})
	dialogs.app = app
	var menuBar *application.Menu
	menuBar, viewThemeMenu = newApplicationMenu(func(mode server.ThemeMode) {
		if mainWindow != nil {
			mainWindow.ExecJS(chooseThemeScript(mode))
		}
	})
	app.Menu.Set(menuBar)
	mainWindow = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "dbpad",
		Width:     1440,
		Height:    900,
		MinWidth:  900,
		MinHeight: 560,
		// Transparent title bar over the window background, which the page sets to match its theme. The window keeps
		// the system appearance: a forced one would also decide the page's prefers-color-scheme.
		BackgroundColour: titleBarColour(server.WindowThemeDark),
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBar{
				AppearsTransparent: true,
				HideTitle:          true,
			},
		},
		URL: "/",
	})
	return app.Run()
}

// titleBarColour equals --canvas in web/src/theme.css.
func titleBarColour(theme server.WindowTheme) application.RGBA {
	if theme == server.WindowThemeLight {
		return application.NewRGB(236, 237, 243)
	}
	return application.NewRGB(15, 16, 19)
}

// singleInstanceID is unique per data directory, so a throwaway instance (-data-dir) can run next to the real one.
func singleInstanceID(dataDirectory string) string {
	absolute, err := filepath.Abs(dataDirectory)
	if err != nil {
		absolute = dataDirectory
	}
	digest := sha256.Sum256([]byte(absolute))
	return "tech.avinya.dbpad." + hex.EncodeToString(digest[:8])
}

// maxLogBytes is the size above which the log starts over at the next launch.
const maxLogBytes = 1 << 20

// logToFile sends the log and the trace of a crash to logPath as well: an app opened from Finder has no stderr.
func logToFile(logPath string) error {
	openFlags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fileInfo, err := os.Stat(logPath); err == nil && fileInfo.Size() > maxLogBytes {
		openFlags |= os.O_TRUNC
	}
	logFile, err := os.OpenFile(logPath, openFlags, 0o600)
	if err != nil {
		return err
	}
	log.SetOutput(io.MultiWriter(logFile, os.Stderr)) // the file first: a Windows app has no stderr, and a failed write ends the list
	return debug.SetCrashOutput(logFile, debug.CrashOptions{})
}

// ensurePersonalProfiles creates the personal file with a commented example
// when it does not exist yet.
func ensurePersonalProfiles(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString(exampleProfiles)
	return err
}
