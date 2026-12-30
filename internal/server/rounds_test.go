package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/jobs"
	"dbpad/internal/store"
)

// steppedRunner sends its batches one at a time, as the test releases them.
type steppedRunner struct {
	fakeRunner
	release chan struct{}
	stopped chan error
	err     error
}

func (runner steppedRunner) Run(ctx context.Context, _, _, _ string, _ core.QueryRequest, sink core.ResultSink) (core.QuerySummary, error) {
	if runner.err != nil {
		return core.QuerySummary{}, runner.err
	}
	for batch := range 3 {
		select {
		case <-runner.release:
		case <-ctx.Done():
			runner.stopped <- ctx.Err()
			return core.QuerySummary{}, ctx.Err()
		}
		if batch == 0 {
			_ = sink.Columns([]core.Column{{Name: "id"}})
		}
		if err := sink.Rows([][]any{{fmt.Sprintf("row-%d é", batch)}}); err != nil {
			return core.QuerySummary{}, err
		}
	}
	return core.QuerySummary{HasResultSet: true, RowsReturned: 3}, nil
}

type fakeHistory struct{ HistoryStore }

func (fakeHistory) AddHistory(context.Context, store.HistoryEntry) (int64, error) { return 1, nil }

const roundQuery = `{"sessionId":"s","queryId":"q","profileId":"p","sql":"select 1"}`

func roundHandler(t *testing.T, runner QueryRunner) *httptest.Server {
	t.Helper()
	testServer := httptest.NewServer(New(Config{
		Runner: runner, BufferedResponses: true, History: fakeHistory{},
		ProfileByID: func(string) (core.Profile, bool) { return core.Profile{ID: "p"}, true },
	}))
	t.Cleanup(testServer.Close)
	return testServer
}

func readRound(t *testing.T, response *http.Response, err error) (body, next string, status int) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	content, _ := io.ReadAll(response.Body)
	return string(content), response.Header.Get(roundHeader), response.StatusCode
}

func TestQueryRowsArriveInRounds(t *testing.T) {
	runner := steppedRunner{release: make(chan struct{}, 3)}
	testServer := roundHandler(t, runner)
	nextRound := func(streamID string) (string, string, int) {
		response, err := http.Get(testServer.URL + "/api/streams/" + streamID)
		return readRound(t, response, err)
	}
	// nothing is ready within the first round: 202, and the stream goes on
	response, err := http.Post(testServer.URL+"/api/query", "application/json", strings.NewReader(roundQuery))
	body, streamID, status := readRound(t, response, err)
	if status != http.StatusAccepted || body != "" || streamID == "" {
		t.Fatalf("empty round: %d %q %q", status, body, streamID)
	}
	joined := ""
	for batch := range 3 {
		runner.release <- struct{}{}
		// each batch is readable before the next one is even produced
		for !strings.Contains(joined, fmt.Sprintf("row-%d é", batch)) {
			if streamID == "" {
				t.Fatalf("the stream ended before row %d: %s", batch, joined)
			}
			body, streamID, status = nextRound(streamID)
			if status != http.StatusOK {
				t.Fatalf("status %d: %s", status, body)
			}
			joined += body
		}
	}
	for streamID != "" {
		body, streamID, _ = nextRound(streamID)
		joined += body
	}
	lines := strings.Split(strings.TrimSpace(joined), "\n")
	if len(lines) != 5 || !strings.Contains(lines[0], `"columns"`) || !strings.Contains(lines[4], `"done"`) {
		t.Errorf("joined rounds: %q", lines)
	}
}

func TestRoundsKeepTheErrorStatus(t *testing.T) {
	testServer := roundHandler(t, steppedRunner{err: core.ErrSessionBusy})
	response, err := http.Post(testServer.URL+"/api/query", "application/json", strings.NewReader(roundQuery))
	body, streamID, status := readRound(t, response, err)
	for streamID != "" {
		response, err := http.Get(testServer.URL + "/api/streams/" + streamID)
		body, streamID, status = readRound(t, response, err)
		if status == http.StatusConflict {
			break
		}
	}
	if status != http.StatusConflict || !strings.Contains(body, "message") {
		t.Errorf("busy session: %d %s", status, body)
	}
}

func TestAbandonedAndFullStreams(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stream := &roundStream{stop: stop, header: http.Header{}, changed: make(chan struct{})}
	if _, err := stream.Write(make([]byte, roundBuffer)); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := stream.Write([]byte("more")); result <- err }()
	select {
	case err := <-result:
		t.Fatalf("a full stream took more data: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	stream.abandon()
	if err := <-result; err == nil || ctx.Err() == nil {
		t.Errorf("abandoned: write error %v, context %v", err, ctx.Err())
	}
}

func TestJobEventsArriveInRounds(t *testing.T) {
	registry := jobs.NewRegistry()
	job := registry.Start("test", "a job", func(_ context.Context, running *jobs.Job) jobs.Result {
		running.Log("first line", false)
		time.Sleep(50 * time.Millisecond)
		running.Log("second line", false)
		return jobs.Result{}
	})
	testServer := httptest.NewServer(New(Config{Jobs: registry, BufferedResponses: true}))
	defer testServer.Close()
	response, err := http.Get(testServer.URL + "/api/jobs/" + job.ID + "/events")
	joined, streamID, _ := readRound(t, response, err)
	for streamID != "" {
		response, err := http.Get(testServer.URL + "/api/streams/" + streamID)
		var body string
		body, streamID, _ = readRound(t, response, err)
		joined += body
	}
	if strings.Count(joined, "first line") != 1 || strings.Count(joined, "second line") != 1 || !strings.Contains(joined, `"done"`) {
		t.Errorf("joined rounds: %s", joined)
	}
}
