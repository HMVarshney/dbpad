// Package coretest has helpers shared by module integration tests.
package coretest

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"sync/atomic"
	"testing"

	"dbpad/internal/core"
)

// CollectingSink keeps every column and row it receives.
type CollectingSink struct {
	ReceivedColumns []core.Column
	ReceivedRows    [][]any
	BatchCount      int
}

func (sink *CollectingSink) Columns(columns []core.Column) error {
	sink.ReceivedColumns = columns
	return nil
}

func (sink *CollectingSink) Rows(rowBatch [][]any) error {
	sink.ReceivedRows = append(sink.ReceivedRows, rowBatch...)
	sink.BatchCount++
	return nil
}

// AssertJSONSafe fails when a row cannot be marshalled for the UI.
func (sink *CollectingSink) AssertJSONSafe(t *testing.T) {
	t.Helper()
	if _, err := json.Marshal(sink.ReceivedRows); err != nil {
		t.Fatalf("rows are not JSON-serializable: %v", err)
	}
}

// TestPort returns the port in environment variable name, or skips the test.
func TestPort(t *testing.T, name string) int {
	t.Helper()
	portText := os.Getenv(name)
	if portText == "" {
		t.Skipf("%s not set; skipping integration test", name)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("%s=%q is not a port", name, portText)
	}
	return port
}

var queryCounter atomic.Int64

// NextQueryID returns a unique query ID for a test.
func NextQueryID(t *testing.T) string {
	return t.Name() + "-" + strconv.FormatInt(queryCounter.Add(1), 10)
}

// MustOpenSession opens a source and one session on it, or fails the test.
func MustOpenSession(t *testing.T, opener core.Opener, profile core.Profile) core.SQLSession {
	t.Helper()
	openedSource, err := opener(context.Background(), profile, "", "")
	if err != nil {
		t.Fatalf("open %s: %v", profile.Kind, err)
	}
	t.Cleanup(func() { _ = openedSource.Close() })
	session, err := openedSource.(core.SQLSource).OpenSession(context.Background())
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// NoSecrets is a SecretStore for local test servers without passwords.
type NoSecrets struct{}

func (NoSecrets) Password(profileID string) (string, error) { return "", nil }

// NewManager returns a manager with one profile.
func NewManager(t *testing.T, opener core.Opener, profile core.Profile) *core.Manager {
	manager := core.NewManager(map[core.Kind]core.Opener{profile.Kind: opener}, NoSecrets{},
		func(profileID string) (core.Profile, bool) { return profile, profileID == profile.ID })
	t.Cleanup(manager.CloseAll)
	return manager
}

// ManagerRun runs a statement in a manager session and collects the result.
func ManagerRun(t *testing.T, manager *core.Manager, sessionID string, profileID string, statement string, rowCap int, params map[string]any) (*CollectingSink, core.QuerySummary, error) {
	t.Helper()
	sink := &CollectingSink{}
	summary, err := manager.Run(context.Background(), sessionID, profileID, "", core.QueryRequest{QueryID: NextQueryID(t), SQL: statement, RowCap: rowCap, Params: params}, sink)
	return sink, summary, err
}
