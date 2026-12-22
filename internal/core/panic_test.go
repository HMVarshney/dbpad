package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dbpad/internal/core"
	"dbpad/internal/core/coretest"
)

type panickingSource struct{ closedSessions *int }

func (panickingSource) Kind() core.Kind                 { return core.KindClickHouse }
func (panickingSource) Capabilities() []core.Capability { return nil }
func (panickingSource) Close() error                    { return nil }
func (panickingSource) ServerVersion() string           { return "" }
func (panickingSource) VersionSupported() bool          { return true }
func (source panickingSource) OpenSession(context.Context) (core.SQLSession, error) {
	return panickingSession(source), nil
}

type panickingSession struct{ closedSessions *int }

func (session panickingSession) Close() error         { *session.closedSessions++; return nil }
func (panickingSession) Cancel(context.Context) error { return nil }
func (panickingSession) Query(_ context.Context, request core.QueryRequest, _ core.ResultSink) (core.QuerySummary, error) {
	if request.SQL == "panic" {
		panic("boom")
	}
	return core.QuerySummary{}, nil
}

func TestPanicInAStatementIsAnErrorAndDropsTheSession(t *testing.T) {
	closedSessions := 0
	opener := func(context.Context, core.Profile, string, string) (core.Source, error) {
		return panickingSource{&closedSessions}, nil
	}
	profile := core.Profile{ID: "p", Kind: core.KindClickHouse}
	manager := coretest.NewManager(t, opener, profile)
	_, _, err := coretest.ManagerRun(t, manager, "tab", "p", "panic", 10, nil)
	if !errors.Is(err, core.ErrSessionLost) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("got %v", err)
	}
	if closedSessions != 1 {
		t.Fatalf("closed %d sessions, want 1", closedSessions)
	}
	if _, _, err := coretest.ManagerRun(t, manager, "tab", "p", "fine", 10, nil); err != nil {
		t.Fatalf("the tab is unusable after the panic: %v", err)
	}
	err = manager.WithSession(context.Background(), "tab", "p", "", func(core.SQLSession) error { panic("edit boom") })
	if err == nil || closedSessions != 2 {
		t.Fatalf("edit panic: err %v, closed %d sessions, want 2", err, closedSessions)
	}
}
