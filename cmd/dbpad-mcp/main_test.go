package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"dbpad/internal/core/coretest"
	"dbpad/internal/settings"
)

const childVariable = "DBPAD_MCP_TEST_CHILD"

// TestMain lets the test binary stand in for dbpad-mcp, so the test talks to a real process over stdin and stdout.
func TestMain(m *testing.M) {
	if os.Getenv(childVariable) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) (text string, isError bool) {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	encodedContent, err := json.Marshal(result.Content)
	if err != nil {
		t.Fatal(err)
	}
	return string(encodedContent), result.IsError
}

func TestOverStdio(t *testing.T) {
	port := coretest.TestPort(t, "DBPAD_TEST_PG_PORT")
	directory := t.TempDir()
	profilesPath := filepath.Join(directory, "profiles.yaml")
	profilesText := fmt.Sprintf("profiles:\n  - {id: dbpad-mcp-test, name: Example, kind: postgres, host: 127.0.0.1, port: %d, database: postgres, user: dbpad}\n", port)
	if err := os.WriteFile(profilesPath, []byte(profilesText), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(os.Args[0], "-personal-profiles", profilesPath, "-data-dir", directory)
	command.Env = append(os.Environ(), childVariable+"=1", "DBPAD_SHARED_PROFILES=")
	command.Stderr = os.Stderr
	ctx, cancelTest := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelTest()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	listedTools, err := session.ListTools(ctx, nil)
	if err != nil || len(listedTools.Tools) != 12 {
		t.Fatalf("tools: %+v %v", listedTools, err)
	}
	for _, tool := range listedTools.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
	}
	query := map[string]any{"connection": "Example", "sql": "select 41 + 1 as answer, null as nothing, array[1, 2] as numbers"}
	if text, isError := callTool(t, session, "run_query", query); !isError || !strings.Contains(text, "AI access is off") {
		t.Fatalf("before opting in: %s", text)
	}
	// the app turns access on while this process runs
	settingsStore := settings.NewStore(filepath.Join(directory, "settings.yaml"))
	if err := settingsStore.SetAIAccess("dbpad-mcp-test", true); err != nil {
		t.Fatal(err)
	}
	if text, isError := callTool(t, session, "list_connections", map[string]any{}); isError || !strings.Contains(text, "Example") || strings.Contains(text, "127.0.0.1") {
		t.Fatalf("connections: %s", text)
	}
	if text, isError := callTool(t, session, "run_query", query); isError || !strings.Contains(text, "42") {
		t.Fatalf("query: %s", text)
	}
	if text, isError := callTool(t, session, "run_query", map[string]any{"connection": "Example", "sql": "drop table example"}); !isError || !strings.Contains(text, "not allowed") {
		t.Fatalf("drop: %s", text)
	}
	if text, isError := callTool(t, session, "search_history", map[string]any{"search": "41 + 1"}); isError || !strings.Contains(text, "as nothing") {
		t.Fatalf("history: %s", text)
	}
	if err := settingsStore.SetAIAccess("dbpad-mcp-test", false); err != nil {
		t.Fatal(err)
	}
	if _, isError := callTool(t, session, "run_query", query); !isError {
		t.Fatal("ran after access was turned off")
	}
}
