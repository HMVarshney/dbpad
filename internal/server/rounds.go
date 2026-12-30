package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// Where the web view gets a response only once it is complete (Windows), a streamed response is sent as rounds: each
// one carries what was written since the last, and names the stream to continue in roundHeader. The page asks for the
// next round at once (streamLines in web/src/api.ts), so rows still appear as they arrive.

// roundHeader is set on every round but the last.
const roundHeader = "X-Dbpad-Continue"

const (
	// roundWait ends a round that has nothing to say yet, so that waiting streams never hold up other requests.
	roundWait = time.Second
	// roundBuffer is how much a stream may write ahead of the page before it has to wait.
	roundBuffer = 4 << 20
	// abandonedAfter is how long the page may take to ask for the next round before the work is stopped.
	abandonedAfter = 2 * time.Minute
)

var errStreamStopped = errors.New("the stream was stopped")

// roundStream is the http.ResponseWriter of a streaming handler whose output is fetched in rounds.
type roundStream struct {
	stop   context.CancelFunc
	header http.Header

	mutex     sync.Mutex
	changed   chan struct{} // closed and replaced on every change
	status    int           // 0 = nothing written yet
	announced bool          // the status went out with an earlier round
	pending   bytes.Buffer
	finished  bool
	stopped   bool
	abandoned *time.Timer
}

func (stream *roundStream) notify() {
	close(stream.changed)
	stream.changed = make(chan struct{})
}

func (stream *roundStream) Header() http.Header { return stream.header }

func (stream *roundStream) WriteHeader(status int) {
	stream.mutex.Lock()
	defer stream.mutex.Unlock()
	if stream.status == 0 {
		stream.status = status
		stream.notify()
	}
}

func (stream *roundStream) Write(data []byte) (int, error) {
	stream.WriteHeader(http.StatusOK)
	stream.mutex.Lock()
	for stream.pending.Len() >= roundBuffer && !stream.stopped {
		changed := stream.changed
		stream.mutex.Unlock()
		<-changed
		stream.mutex.Lock()
	}
	defer stream.mutex.Unlock()
	if stream.stopped {
		return 0, errStreamStopped
	}
	stream.pending.Write(data)
	stream.notify()
	return len(data), nil
}

// Flush has nothing to do: whatever is written goes out with the next round.
func (stream *roundStream) Flush() {}

func (stream *roundStream) finish() {
	stream.mutex.Lock()
	defer stream.mutex.Unlock()
	stream.finished = true
	stream.notify()
}

// abandon stops the work of a stream nobody reads.
func (stream *roundStream) abandon() {
	stream.mutex.Lock()
	stream.stopped = true
	stream.notify()
	stream.mutex.Unlock()
	stream.stop()
}

// failing: an error answer is sent whole, once it is finished. The caller holds the mutex.
func (stream *roundStream) failing() bool { return stream.status >= http.StatusBadRequest }

// ready waits until there is something to send, at most roundWait.
func (stream *roundStream) ready(ctx context.Context) {
	timeout := time.NewTimer(roundWait)
	defer timeout.Stop()
	for {
		stream.mutex.Lock()
		hasNews := stream.finished || stream.pending.Len() > 0 && !stream.failing()
		changed := stream.changed
		stream.mutex.Unlock()
		if hasNews {
			return
		}
		select {
		case <-changed:
		case <-timeout.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// roundStreams are the streams with a round still to come.
type roundStreams struct {
	mutex sync.Mutex
	byID  map[string]*roundStream
}

// streamed makes a streaming handler work where responses are buffered; elsewhere it is the handler itself.
func (apiServer *server) streamed(handler http.HandlerFunc) http.HandlerFunc {
	if !apiServer.config.BufferedResponses {
		return handler
	}
	return func(w http.ResponseWriter, r *http.Request) {
		// the work goes on after this request is answered, so it needs its own context and the whole body
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		ctx, stop := context.WithCancel(context.WithoutCancel(r.Context()))
		stream := &roundStream{stop: stop, header: http.Header{}, changed: make(chan struct{})}
		detached := r.Clone(ctx)
		detached.Body = io.NopCloser(bytes.NewReader(body))
		go func() {
			defer stop()
			defer stream.finish()
			defer recoverPanic(stream, detached)
			handler(stream, detached)
		}()
		randomBytes := make([]byte, 16)
		_, _ = rand.Read(randomBytes)
		apiServer.sendRound(w, r, hex.EncodeToString(randomBytes), stream)
	}
}

// GET /api/streams/{streamId}: the next round of a streamed response.
func (apiServer *server) handleNextRound(w http.ResponseWriter, r *http.Request) {
	streamID := r.PathValue("streamId")
	apiServer.rounds.mutex.Lock()
	stream, found := apiServer.rounds.byID[streamID]
	delete(apiServer.rounds.byID, streamID)
	apiServer.rounds.mutex.Unlock()
	if !found {
		writeError(w, http.StatusNotFound, "this result is no longer available: run it again")
		return
	}
	stream.abandoned.Stop()
	apiServer.sendRound(w, r, streamID, stream)
}

// sendRound answers with what the stream has now. Until the handler has decided on a status the answer is 202.
func (apiServer *server) sendRound(w http.ResponseWriter, r *http.Request, streamID string, stream *roundStream) {
	stream.ready(r.Context())
	stream.mutex.Lock()
	status := http.StatusOK
	switch {
	case !stream.finished && (stream.status == 0 || stream.failing()):
		status = http.StatusAccepted
	case !stream.announced && stream.status != 0:
		status, stream.announced = stream.status, true
		for name, values := range stream.header {
			w.Header()[name] = values
		}
	}
	var data []byte
	if status != http.StatusAccepted {
		data = bytes.Clone(stream.pending.Bytes())
		stream.pending.Reset()
	}
	isLast := stream.finished
	stream.notify() // a writer may be waiting for room
	stream.mutex.Unlock()

	if !isLast {
		w.Header().Set(roundHeader, streamID)
		apiServer.rounds.mutex.Lock()
		stream.abandoned = time.AfterFunc(abandonedAfter, func() {
			apiServer.rounds.mutex.Lock()
			delete(apiServer.rounds.byID, streamID)
			apiServer.rounds.mutex.Unlock()
			stream.abandon()
		})
		apiServer.rounds.byID[streamID] = stream
		apiServer.rounds.mutex.Unlock()
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
