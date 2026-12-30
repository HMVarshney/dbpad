// Package tools finds the PostgreSQL client programs dbpad runs for dump
// restore and export (psql, pg_restore, pg_dump) and reads their versions.
// A GUI app has a minimal PATH, so well-known install folders are searched
// explicitly.
package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"dbpad/internal/childprocess"
)

// Tool is one found program.
type Tool struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	// Major is the version's major part as PostgreSQL names it: "16", or
	// "9.6" for the old numbering.
	Major string `json:"major"`
	// order sorts versions ("9.6" < "10" < "16").
	order int
}

// Set is what was found; a nil field means the program is missing.
type Set struct {
	Psql      *Tool `json:"psql,omitempty"`
	PgRestore *Tool `json:"pgRestore,omitempty"`
	PgDump    *Tool `json:"pgDump,omitempty"`
	// BinDir echoes the configured folder.
	BinDir string `json:"binDir,omitempty"`
	// Candidates lists every folder with client tools that was found.
	Candidates []Candidate `json:"candidates,omitempty"`
}

var programNames = [3]string{"psql", "pg_restore", "pg_dump"}

// defaultDirectories are searched after the configured folder.
// (glob patterns are expanded). DataGrip-era Homebrew installs keep the
// newest client in the libpq keg, so every location is checked and the
// highest version wins.
var defaultDirectories = append([]string{
	"/opt/homebrew/opt/libpq/bin",
	"/opt/homebrew/opt/postgresql@*/bin",
	"/opt/homebrew/bin",
	"/usr/local/opt/libpq/bin",
	"/usr/local/opt/postgresql@*/bin",
	"/usr/local/bin",
	"/Applications/Postgres.app/Contents/Versions/*/bin",
	"/Library/PostgreSQL/*/bin",
}, windowsDirectories()...)

// windowsDirectories are where the PostgreSQL installer for Windows puts the programs.
func windowsDirectories() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	return []string{filepath.Join(os.Getenv("ProgramFiles"), "PostgreSQL", "*", "bin")}
}

// installHint says how to get the client tools of a major version on this system.
func installHint(major string) string {
	if runtime.GOOS == "windows" {
		return "from postgresql.org/download/windows"
	}
	return "e.g. `brew install postgresql@" + major + "`"
}

// Candidate is one folder holding client programs, for the settings UI.
type Candidate struct {
	Directory string `json:"directory"`
	Psql      string `json:"psql,omitempty"`
	PgRestore string `json:"pgRestore,omitempty"`
	PgDump    string `json:"pgDump,omitempty"`
}

var versionPattern = regexp.MustCompile(`(\d+)(?:\.(\d+))?(?:\.(\d+))?`)

// ParseVersion reads the version out of `<tool> --version` output such as
// "pg_dump (PostgreSQL) 16.9 (Homebrew)" or "psql (PostgreSQL) 9.6.24".
func ParseVersion(versionOutput string) (version string, major string, order int, err error) {
	const productMarker = "(PostgreSQL)"
	if markerStart := strings.Index(versionOutput, productMarker); markerStart >= 0 {
		versionOutput = versionOutput[markerStart+len(productMarker):]
	}
	parts := versionPattern.FindStringSubmatch(versionOutput)
	if parts == nil {
		return "", "", 0, fmt.Errorf("cannot read a version from %q", strings.TrimSpace(versionOutput))
	}
	first, _ := strconv.Atoi(parts[1])
	if first >= 10 {
		return parts[0], parts[1], first * 100, nil
	}
	second := 0
	if parts[2] != "" {
		second, _ = strconv.Atoi(parts[2])
	}
	return parts[0], parts[1] + "." + parts[2], first*100 + second, nil
}

// ServerMajor describes a server_version_num (e.g. 160009 → "16", 90624 → "9.6").
func ServerMajor(serverVersionNumber int) (major string, order int) {
	if serverVersionNumber >= 100000 {
		return strconv.Itoa(serverVersionNumber / 10000), serverVersionNumber / 10000 * 100
	}
	first, second := serverVersionNumber/10000, serverVersionNumber/100%100
	return fmt.Sprintf("%d.%d", first, second), first*100 + second
}

// OlderThanServer reports whether the tool's major version is below the server's.
func (tool Tool) OlderThanServer(serverVersionNumber int) bool {
	_, serverOrder := ServerMajor(serverVersionNumber)
	return tool.order < serverOrder
}

func readTool(ctx context.Context, path string) (*Tool, bool) {
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return nil, false
	}
	versionCtx, cancelVersion := context.WithTimeout(ctx, 5*time.Second)
	defer cancelVersion()
	command := exec.CommandContext(versionCtx, path, "--version")
	childprocess.Prepare(command)
	output, err := command.Output()
	if err != nil {
		return nil, false
	}
	version, major, order, err := ParseVersion(string(output))
	if err != nil {
		return nil, false
	}
	return &Tool{Path: path, Version: version, Major: major, order: order}, true
}

// candidateDirectories expands the default locations (globs included) and
// adds the folders on PATH, without duplicates (symlinked kegs count once).
func candidateDirectories() []string {
	var directories []string
	seen := map[string]bool{}
	add := func(directory string) {
		resolved, err := filepath.EvalSymlinks(directory)
		if err != nil || seen[resolved] {
			return
		}
		seen[resolved] = true
		directories = append(directories, directory)
	}
	for _, pattern := range defaultDirectories {
		matches, _ := filepath.Glob(pattern)
		sort.Strings(matches)
		for _, match := range matches {
			add(match)
		}
	}
	for _, programName := range programNames {
		if onPath, err := exec.LookPath(programName); err == nil {
			add(filepath.Dir(onPath))
		}
	}
	return directories
}

// Find locates one program: the configured folder's copy wins outright,
// otherwise the highest version over all candidate folders.
func Find(ctx context.Context, program string, configuredDirectory string) *Tool {
	if configuredDirectory != "" {
		if tool, found := readTool(ctx, filepath.Join(configuredDirectory, childprocess.Executable(program))); found {
			return tool
		}
		return nil
	}
	var best *Tool
	for _, directory := range candidateDirectories() {
		if tool, found := readTool(ctx, filepath.Join(directory, childprocess.Executable(program))); found && (best == nil || tool.order > best.order) {
			best = tool
		}
	}
	return best
}

// Discover finds all three programs. With a configured folder only that
// folder is used. Otherwise the folder with the highest version that has all
// three programs wins (so they come from one install), and a program missing
// there is taken from the best folder that has it.
func Discover(ctx context.Context, configuredDirectory string) Set {
	found := Set{BinDir: configuredDirectory}
	type folder struct {
		directory string
		tools     [3]*Tool
	}
	var folders []folder
	for _, directory := range candidateDirectories() {
		var entry folder
		entry.directory = directory
		any := false
		for index, programName := range programNames {
			if tool, ok := readTool(ctx, filepath.Join(directory, childprocess.Executable(programName))); ok {
				entry.tools[index] = tool
				any = true
			}
		}
		if any {
			folders = append(folders, entry)
			candidate := Candidate{Directory: directory}
			if entry.tools[0] != nil {
				candidate.Psql = entry.tools[0].Version
			}
			if entry.tools[1] != nil {
				candidate.PgRestore = entry.tools[1].Version
			}
			if entry.tools[2] != nil {
				candidate.PgDump = entry.tools[2].Version
			}
			found.Candidates = append(found.Candidates, candidate)
		}
	}
	if configuredDirectory != "" {
		found.Psql = Find(ctx, "psql", configuredDirectory)
		found.PgRestore = Find(ctx, "pg_restore", configuredDirectory)
		found.PgDump = Find(ctx, "pg_dump", configuredDirectory)
		return found
	}
	highest := func(entry folder) int {
		best := 0
		for _, tool := range entry.tools {
			if tool != nil && tool.order > best {
				best = tool.order
			}
		}
		return best
	}
	complete := func(entry folder) bool {
		return entry.tools[0] != nil && entry.tools[1] != nil && entry.tools[2] != nil
	}
	var chosen *folder
	for index := range folders {
		entry := folders[index]
		if chosen == nil || (complete(entry) && !complete(*chosen)) ||
			(complete(entry) == complete(*chosen) && highest(entry) > highest(*chosen)) {
			chosen = &folders[index]
		}
	}
	if chosen != nil {
		found.Psql, found.PgRestore, found.PgDump = chosen.tools[0], chosen.tools[1], chosen.tools[2]
	}
	slots := [3]**Tool{&found.Psql, &found.PgRestore, &found.PgDump}
	for index, slot := range slots {
		if *slot != nil {
			continue
		}
		for _, entry := range folders {
			if entry.tools[index] != nil && (*slot == nil || entry.tools[index].order > (*slot).order) {
				*slot = entry.tools[index]
			}
		}
	}
	return found
}

// MissingMessage explains how to get a missing program.
func MissingMessage(program string) string {
	return program + " was not found. Install the Postgres client tools (" + installHint("17") + ") or set the binaries folder in Settings."
}

// CheckDumpVersion refuses an export when pg_dump is older than the server.
func CheckDumpVersion(pgDump Tool, serverVersionNumber int) error {
	if !pgDump.OlderThanServer(serverVersionNumber) {
		return nil
	}
	serverMajor, _ := ServerMajor(serverVersionNumber)
	return fmt.Errorf("pg_dump %s can't dump a Postgres %s server. Install Postgres %s client tools (%s) or set the binaries folder in Settings.",
		pgDump.Major, serverMajor, serverMajor, installHint(serverMajor))
}
