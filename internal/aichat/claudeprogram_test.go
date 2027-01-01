package aichat

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFindClaudeProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("makes symbolic links")
	}
	const windowsPackage = "AppData/npm/node_modules/@anthropic-ai/claude-code/"
	macPackage := "opt/lib/node_modules/@anthropic-ai/claude-code/"
	macProgram := "node_modules/@anthropic-ai/claude-code-" + runtime.GOOS + "-arm64/claude"
	for _, testCase := range []struct {
		name            string
		windows         bool
		programs, stubs []string
		// link is a symbolic link and what it points to
		link [2]string
		want string
	}{
		{name: "npm on Windows", windows: true, programs: []string{windowsPackage + "bin/claude.exe"}, stubs: []string{"AppData/npm/claude.cmd"}, want: windowsPackage + "bin/claude.exe"},
		{name: "npm on Windows without install scripts", windows: true, stubs: []string{windowsPackage + "bin/claude.exe"},
			programs: []string{windowsPackage + "node_modules/@anthropic-ai/claude-code-win32-x64/claude.exe"},
			want:     windowsPackage + "node_modules/@anthropic-ai/claude-code-win32-x64/claude.exe"},
		{name: "system package beside it", windows: true, stubs: []string{windowsPackage + "bin/claude.exe"},
			programs: []string{"AppData/npm/node_modules/@anthropic-ai/claude-code-win32-arm64/claude.exe"},
			want:     "AppData/npm/node_modules/@anthropic-ai/claude-code-win32-arm64/claude.exe"},
		{name: "npm folder from PATH", windows: true, programs: []string{"opt/bin/node_modules/@anthropic-ai/claude-code/bin/claude.exe"}, want: "opt/bin/node_modules/@anthropic-ai/claude-code/bin/claude.exe"},
		{name: "own installer first", windows: true, programs: []string{"home/.local/bin/claude.exe", windowsPackage + "bin/claude.exe"}, want: "home/.local/bin/claude.exe"},
		{name: "pnpm on Windows", windows: true, programs: []string{"LocalAppData/pnpm/global/5/node_modules/@anthropic-ai/claude-code/bin/claude.exe"}, want: "LocalAppData/pnpm/global/5/node_modules/@anthropic-ai/claude-code/bin/claude.exe"},
		{name: "Volta", stubs: []string{"home/.volta/bin/claude"}, want: "home/.volta/bin/claude"},
		{name: "only the placeholder", windows: true, stubs: []string{windowsPackage + "bin/claude.exe", "AppData/npm/claude.cmd"}},
		{name: "npm on Mac", programs: []string{macPackage + "bin/claude.exe"}, link: [2]string{"opt/bin/claude", macPackage + "bin/claude.exe"}, want: macPackage + "bin/claude.exe"},
		{name: "npm on Mac without install scripts", stubs: []string{macPackage + "bin/claude.exe"}, programs: []string{macPackage + macProgram},
			link: [2]string{"opt/bin/claude", macPackage + "bin/claude.exe"}, want: macPackage + macProgram},
		{name: "a small script of the user", stubs: []string{"opt/bin/claude"}, want: "opt/bin/claude"},
		{name: "newest Node of nvm", stubs: []string{"home/.nvm/versions/node/v9.1.0/bin/claude", "home/.nvm/versions/node/v22.3.0/bin/claude"}, want: "home/.nvm/versions/node/v22.3.0/bin/claude"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			create := func(path string, size int64) {
				path = filepath.Join(root, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Truncate(path, size); err != nil {
					t.Fatal(err)
				}
			}
			for _, program := range testCase.programs {
				create(program, minClaudeProgramSize)
			}
			for _, stub := range testCase.stubs {
				create(stub, 500)
			}
			if testCase.link[0] != "" {
				if err := os.MkdirAll(filepath.Join(root, "opt", "bin"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, testCase.link[1]), filepath.Join(root, testCase.link[0])); err != nil {
					t.Fatal(err)
				}
			}
			found := programSearch{windows: testCase.windows, homeDirectory: filepath.Join(root, "home"), appData: filepath.Join(root, "AppData"), localAppData: filepath.Join(root, "LocalAppData"),
				searchPath: []string{"", ".", filepath.Join(root, "opt", "bin")}}.find()
			want := testCase.want
			if want != "" {
				want = filepath.Join(root, want)
			}
			if testCase.link[0] != "" {
				if found, err = filepath.EvalSymlinks(found); err != nil {
					t.Fatal(err)
				}
			}
			if found != want {
				t.Errorf("found %q, want %q", found, want)
			}
		})
	}
}

func writeProgram(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeProgramFallbacks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs shell scripts")
	}
	home := t.TempDir()
	program := filepath.Join(home, "odd place", "claude")
	writeProgram(t, program, "")
	search := programSearch{homeDirectory: home}
	for _, chosenPath := range []string{program, filepath.Dir(program), "  \"" + program + "\" ", "~/odd place/claude"} {
		if found := search.programAt(chosenPath); found != program {
			t.Errorf("%q: %q", chosenPath, found)
		}
	}
	for _, chosenPath := range []string{"", "claude", home, "/no/such/claude"} {
		if found := search.programAt(chosenPath); found != "" {
			t.Errorf("%q: %q", chosenPath, found)
		}
	}
	onWindows := programSearch{windows: true, homeDirectory: home}
	npmProgram := filepath.Join(home, "npm", "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	writeProgram(t, npmProgram, strings.Repeat("x", minClaudeProgramSize))
	writeProgram(t, filepath.Join(home, "npm", "claude.cmd"), "")
	if found := onWindows.programAt(filepath.Join(home, "npm", "claude.cmd")); found == "" || filepath.Base(found) != "claude.exe" {
		t.Errorf("claude.cmd: %q", found)
	}

	writeProgram(t, filepath.Join(home, ".npmrc"), "//registry.example/:_authToken=x\nprefix = ${HOME}/packages\n")
	if prefix := search.npmrcPrefix(); prefix != filepath.Join(home, "packages") {
		t.Errorf("prefix: %q", prefix)
	}

	shell := filepath.Join(home, "shell")
	writeProgram(t, shell, "#!/bin/sh\necho welcome\necho '"+program+"'\nexit 1\n")
	if found := search.askShell(shell); found != program {
		t.Errorf("shell: %q", found)
	}
	writeProgram(t, shell, "#!/bin/sh\necho \"alias claude='something claude'\"\n")
	if found := search.askShell(shell); found != "" {
		t.Errorf("alias: %q", found)
	}
}
