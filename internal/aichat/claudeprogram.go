package aichat

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// minClaudeProgramSize tells the real program (hundreds of MB) from the placeholder npm leaves when it skips install scripts.
const minClaudeProgramSize = 1 << 20

// programSearch is where to look for Claude Code.
type programSearch struct {
	windows       bool
	homeDirectory string
	// appData and localAppData are %APPDATA% and %LOCALAPPDATA%, where Windows tools keep global packages.
	appData, localAppData string
	// npmPrefix is where npm was told to install global packages; "" = look in ~/.npmrc.
	npmPrefix  string
	searchPath []string
}

func thisComputer() programSearch {
	homeDirectory, _ := os.UserHomeDir()
	return programSearch{
		windows: runtime.GOOS == "windows", homeDirectory: homeDirectory, appData: os.Getenv("APPDATA"), localAppData: os.Getenv("LOCALAPPDATA"),
		npmPrefix: cmp.Or(os.Getenv("NPM_CONFIG_PREFIX"), os.Getenv("npm_config_prefix")), searchPath: filepath.SplitList(os.Getenv("PATH")),
	}
}

// FindClaudeCode returns the program of Claude Code, "" when there is none. It tries the path the user chose ("" = none),
// then the folders of installers and package managers and PATH, and last asks the user's shell, which knows folders an app
// started from the Finder does not.
func FindClaudeCode(chosenPath string) string {
	search := thisComputer()
	if programPath := search.programAt(chosenPath); programPath != "" {
		return programPath
	}
	if programPath := search.find(); programPath != "" {
		return programPath
	}
	if search.windows {
		return ""
	}
	return search.askShell(cmp.Or(os.Getenv("SHELL"), "/bin/zsh"))
}

func (search programSearch) find() string {
	for _, directory := range search.directories() {
		if !filepath.IsAbs(directory) {
			continue // never the current folder
		}
		if programPath := search.programIn(directory); programPath != "" {
			return programPath
		}
	}
	return ""
}

func (search programSearch) directories() []string {
	home := func(elements ...string) string {
		return filepath.Join(append([]string{search.homeDirectory}, elements...)...)
	}
	directories := []string{home(".local", "bin"), home(".claude", "local")}
	npmPrefix := cmp.Or(search.npmPrefix, search.npmrcPrefix())
	if search.windows {
		if npmPrefix != "" {
			directories = append(directories, npmPrefix)
		}
		if search.appData != "" {
			directories = append(directories, filepath.Join(search.appData, "npm"))
		}
		directories = append(directories, search.searchPath...)
		directories = append(directories, home(".bun", "bin"), home("scoop", "shims"))
		if search.localAppData != "" {
			directories = append(directories, filepath.Join(search.localAppData, "Microsoft", "WinGet", "Links"), filepath.Join(search.localAppData, "Volta", "bin"))
			pnpmFolders, _ := filepath.Glob(filepath.Join(search.localAppData, "pnpm", "global", "*"))
			directories = append(directories, pnpmFolders...)
		}
		return directories
	}
	if npmPrefix != "" {
		directories = append(directories, filepath.Join(npmPrefix, "bin"))
	}
	directories = append(directories, "/opt/homebrew/bin", "/usr/local/bin", home(".npm-global", "bin"))
	directories = append(directories, search.searchPath...)
	directories = append(directories, nodeVersionDirectories(search.homeDirectory)...)
	return append(directories, home(".volta", "bin"), home(".bun", "bin"), home("Library", "pnpm"), home(".local", "share", "pnpm"),
		home(".local", "share", "mise", "shims"), home(".asdf", "shims"))
}

// npmrcPrefix reads only the line of ~/.npmrc that names the folder; the file can also hold tokens.
func (search programSearch) npmrcPrefix() string {
	content, err := os.ReadFile(filepath.Join(search.homeDirectory, ".npmrc"))
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(content)) {
		name, value, found := strings.Cut(line, "=")
		if found && strings.TrimSpace(name) == "prefix" {
			return search.expandHome(strings.ReplaceAll(strings.Trim(strings.TrimSpace(value), `"'`), "${HOME}", search.homeDirectory))
		}
	}
	return ""
}

func (search programSearch) expandHome(path string) string {
	if rest, found := strings.CutPrefix(path, "~"); found && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		return filepath.Join(search.homeDirectory, rest)
	}
	return path
}

// programAt reads a path the user typed: the program, npm's claude.cmd, or the folder that holds either.
func (search programSearch) programAt(chosenPath string) string {
	chosenPath = search.expandHome(strings.Trim(strings.TrimSpace(chosenPath), `"'`))
	if !filepath.IsAbs(chosenPath) {
		return ""
	}
	info, err := os.Stat(chosenPath)
	switch {
	case err != nil:
		return ""
	case info.IsDir():
		return search.programIn(chosenPath)
	case search.windows && !strings.EqualFold(filepath.Ext(chosenPath), ".exe"):
		return search.programIn(filepath.Dir(chosenPath))
	}
	return search.checkedProgram(chosenPath)
}

// shellTimeout bounds the start of the user's shell, which runs its own setup files.
const shellTimeout = 5 * time.Second

func (search programSearch) askShell(shellPath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), shellTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, shellPath, "-l", "-i", "-c", "command -v claude")
	command.Dir = search.homeDirectory
	command.WaitDelay = time.Second
	output, _ := command.Output() // setup files may fail or print; only a line that is a program counts
	for line := range strings.Lines(string(output)) {
		if line = strings.TrimSpace(line); filepath.Base(line) == "claude" {
			if programPath := search.programAt(line); programPath != "" {
				return programPath
			}
		}
	}
	return ""
}

func (search programSearch) programIn(directory string) string {
	programName := "claude"
	if search.windows {
		programName = "claude.exe"
	}
	if programPath := search.checkedProgram(filepath.Join(directory, programName)); programPath != "" || !search.windows {
		return programPath
	}
	// npm puts only claude.cmd here; started through it, the arguments would pass through cmd.exe, which changes quotes
	return search.programOfPackage(filepath.Join(directory, "node_modules", "@anthropic-ai", "claude-code"))
}

// checkedProgram returns the path if a program is there; for npm's placeholder it returns the real program, if any.
func (search programSearch) checkedProgram(programPath string) string {
	info, err := os.Stat(programPath)
	if err != nil || !info.Mode().IsRegular() || (!search.windows && info.Mode()&0o111 == 0) {
		return ""
	}
	target, err := filepath.EvalSymlinks(programPath) // npm links its name to the program in the package
	packageDirectory := filepath.Dir(filepath.Dir(target))
	if err != nil || filepath.Base(target) != "claude.exe" || filepath.Base(packageDirectory) != "claude-code" {
		return programPath
	}
	return search.programOfPackage(packageDirectory)
}

// programOfPackage finds the program of an npm package: in its bin folder, or, when npm skipped the install script that
// puts it there, in the package for this system, which npm stores inside or beside it.
func (search programSearch) programOfPackage(packageDirectory string) string {
	system, programName := runtime.GOOS, "claude"
	if search.windows {
		system, programName = "win32", "claude.exe"
	}
	if resolvedDirectory, err := filepath.EvalSymlinks(packageDirectory); err == nil {
		packageDirectory = resolvedDirectory // pnpm links packages from a store
	}
	candidates := []string{filepath.Join(packageDirectory, "bin", "claude.exe")} // this name on every system
	for _, scopeDirectory := range []string{filepath.Join(packageDirectory, "node_modules", "@anthropic-ai"), filepath.Dir(packageDirectory)} {
		for _, processor := range []string{"x64", "arm64"} { // npm installs only the one that fits
			candidates = append(candidates, filepath.Join(scopeDirectory, "claude-code-"+system+"-"+processor, programName))
		}
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Size() >= minClaudeProgramSize {
			return candidate
		}
	}
	return ""
}

// nodeVersionDirectories are the program folders of nvm, newest Node first.
func nodeVersionDirectories(homeDirectory string) []string {
	directories, _ := filepath.Glob(filepath.Join(homeDirectory, ".nvm", "versions", "node", "v*", "bin"))
	versionOf := func(directory string) (version [3]int) {
		_, _ = fmt.Sscanf(strings.TrimPrefix(filepath.Base(filepath.Dir(directory)), "v"), "%d.%d.%d", &version[0], &version[1], &version[2])
		return version
	}
	slices.SortFunc(directories, func(left, right string) int {
		leftVersion, rightVersion := versionOf(left), versionOf(right)
		return cmp.Or(cmp.Compare(rightVersion[0], leftVersion[0]), cmp.Compare(rightVersion[1], leftVersion[1]), cmp.Compare(rightVersion[2], leftVersion[2]))
	})
	return directories
}
