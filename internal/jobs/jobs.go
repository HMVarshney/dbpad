// Package jobs runs long background work (dump restore, dump export, result
// export) outside the HTTP request that started it. A job keeps its progress
// and the last log lines, so an events stream that connects late still gets
// the current state first.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"sync"
	"time"
)

// MaxLogLines is how many trailing log lines a job keeps.
const MaxLogLines = 500

// finishedJobsKept bounds how many finished jobs stay queryable.
const finishedJobsKept = 20

// Progress is how far a job is. BytesTotal 0 means unknown.
type Progress struct {
	BytesDone  int64 `json:"bytesDone"`
	BytesTotal int64 `json:"bytesTotal"`
	RowsDone   int64 `json:"rowsDone"`
}

// Result is the final state of a job.
type Result struct {
	ExitCode   int    `json:"exitCode"`
	DurationMs int64  `json:"durationMs"`
	Errors     int    `json:"errors"`
	Cancelled  bool   `json:"cancelled"`
	Message    string `json:"message,omitempty"`
	// RolledBack is true when a cancelled/failed run used a single transaction.
	RolledBack bool `json:"rolledBack,omitempty"`
}

// Snapshot is a consistent copy of a job's state.
type Snapshot struct {
	ID         string
	Kind       string
	Title      string
	Progress   Progress
	NewLines   []string // log lines after the caller's cursor that are still kept
	LogCursor  int      // total lines ever logged; pass back to the next call
	ErrorLines int
	Result     *Result
	Changed    <-chan struct{} // closed on the next change
}

// Job is one running or finished background task.
type Job struct {
	ID    string
	Kind  string
	Title string

	mutex      sync.Mutex
	progress   Progress
	logLines   []string
	logTotal   int
	errorLines int
	result     *Result
	changed    chan struct{}

	cancelRequested bool
	cancelContext   context.CancelFunc
	onCancel        func()
	finished        chan struct{}
}

func (job *Job) notify() {
	close(job.changed)
	job.changed = make(chan struct{})
}

// SetProgress replaces the progress.
func (job *Job) SetProgress(progress Progress) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.progress = progress
	job.notify()
}

// SetBytes updates the byte counters only.
func (job *Job) SetBytes(bytesDone int64, bytesTotal int64) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.progress.BytesDone, job.progress.BytesTotal = bytesDone, bytesTotal
	job.notify()
}

// SetRows updates the rows counter only.
func (job *Job) SetRows(rowsDone int64) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.progress.RowsDone = rowsDone
	job.notify()
}

// Log appends one line; isError counts it towards the error total.
func (job *Job) Log(line string, isError bool) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.logLines = append(job.logLines, line)
	if len(job.logLines) > MaxLogLines {
		job.logLines = append([]string(nil), job.logLines[len(job.logLines)-MaxLogLines:]...)
	}
	job.logTotal++
	if isError {
		job.errorLines++
	}
	job.notify()
}

// ErrorLines is how many lines were logged as errors so far.
func (job *Job) ErrorLines() int {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.errorLines
}

// Cancel asks the job to stop (idempotent). The job's context is cancelled
// and its onCancel hook runs.
func (job *Job) Cancel() {
	job.mutex.Lock()
	already := job.cancelRequested
	job.cancelRequested = true
	hook, cancelContext := job.onCancel, job.cancelContext
	job.mutex.Unlock()
	if already {
		return
	}
	if hook != nil {
		hook() // the hook owns stopping the work (a tab session must not lose its connection)
		return
	}
	if cancelContext != nil {
		cancelContext()
	}
}

// CancelRequested reports whether Cancel was called.
func (job *Job) CancelRequested() bool {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	return job.cancelRequested
}

// OnCancel replaces the default cancel behaviour (cancelling the job's
// context) with hook, which must stop the work itself.
func (job *Job) OnCancel(hook func()) {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	job.onCancel = hook
}

// Wait blocks until the job finished.
func (job *Job) Wait() { <-job.finished }

// Snapshot returns the state; sinceCursor is the LogCursor of the previous call (0 first).
func (job *Job) Snapshot(sinceCursor int) Snapshot {
	job.mutex.Lock()
	defer job.mutex.Unlock()
	firstKept := job.logTotal - len(job.logLines)
	start := sinceCursor
	if start < firstKept {
		start = firstKept
	}
	var newLines []string
	if start < job.logTotal {
		newLines = append(newLines, job.logLines[start-firstKept:]...)
	}
	return Snapshot{
		ID: job.ID, Kind: job.Kind, Title: job.Title, Progress: job.progress, NewLines: newLines,
		LogCursor: job.logTotal, ErrorLines: job.errorLines, Result: job.result, Changed: job.changed,
	}
}

// Registry owns the jobs.
type Registry struct {
	mutex sync.Mutex
	jobs  map[string]*Job
	order []string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{jobs: map[string]*Job{}} }

func newID() string {
	randomBytes := make([]byte, 8)
	_, _ = rand.Read(randomBytes)
	return hex.EncodeToString(randomBytes)
}

// Start runs work in the background. The context passed to work is cancelled
// by Job.Cancel. work's return value is the final result (DurationMs is set
// here when left zero).
func (registry *Registry) Start(kind string, title string, work func(ctx context.Context, job *Job) Result) *Job {
	return registry.StartWithID(newID(), kind, title, work)
}

// StartWithID is Start with a caller-chosen ID (result export uses the ID as the query ID).
func (registry *Registry) StartWithID(id string, kind string, title string, work func(ctx context.Context, job *Job) Result) *Job {
	jobContext, cancelContext := context.WithCancel(context.Background())
	job := &Job{ID: id, Kind: kind, Title: title, changed: make(chan struct{}), cancelContext: cancelContext, finished: make(chan struct{})}
	registry.mutex.Lock()
	registry.jobs[job.ID] = job
	registry.order = append(registry.order, job.ID)
	registry.mutex.Unlock()
	go func() {
		startedAt := time.Now()
		result := runWork(jobContext, job, work)
		if result.DurationMs == 0 {
			result.DurationMs = time.Since(startedAt).Milliseconds()
		}
		result.Cancelled = result.Cancelled || job.CancelRequested()
		result.Errors = max(result.Errors, 0)
		cancelContext()
		job.mutex.Lock()
		job.result = &result
		job.notify()
		job.mutex.Unlock()
		close(job.finished)
		registry.prune()
	}()
	return job
}

// runWork turns a panic in work into a failed result: uncaught, it would end the whole app.
func runWork(jobContext context.Context, job *Job, work func(ctx context.Context, job *Job) Result) (result Result) {
	defer func() {
		if panicValue := recover(); panicValue != nil {
			log.Printf("dbpad: panic in job %s: %v\n%s", job.Kind, panicValue, debug.Stack())
			result = Result{ExitCode: 1, Errors: 1, Message: fmt.Sprintf("dbpad hit an internal error (details in dbpad.log): %v", panicValue)}
		}
	}()
	return work(jobContext, job)
}

// Get returns a job by ID.
func (registry *Registry) Get(jobID string) (*Job, bool) {
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	job, found := registry.jobs[jobID]
	return job, found
}

// prune forgets the oldest finished jobs beyond finishedJobsKept.
func (registry *Registry) prune() {
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	var finishedIDs []string
	for _, jobID := range registry.order {
		select {
		case <-registry.jobs[jobID].finished:
			finishedIDs = append(finishedIDs, jobID)
		default:
		}
	}
	if len(finishedIDs) <= finishedJobsKept {
		return
	}
	drop := map[string]bool{}
	for _, jobID := range finishedIDs[:len(finishedIDs)-finishedJobsKept] {
		drop[jobID] = true
		delete(registry.jobs, jobID)
	}
	kept := registry.order[:0]
	for _, jobID := range registry.order {
		if !drop[jobID] {
			kept = append(kept, jobID)
		}
	}
	registry.order = kept
}

// ActiveIDs lists jobs that have not finished yet.
func (registry *Registry) ActiveIDs() []string {
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	var active []string
	for jobID, job := range registry.jobs {
		select {
		case <-job.finished:
		default:
			active = append(active, jobID)
		}
	}
	sort.Strings(active)
	return active
}

// Shutdown cancels every running job and waits (up to timeout) for them.
func (registry *Registry) Shutdown(timeout time.Duration) {
	registry.mutex.Lock()
	running := make([]*Job, 0, len(registry.jobs))
	for _, job := range registry.jobs {
		running = append(running, job)
	}
	registry.mutex.Unlock()
	deadline := time.After(timeout)
	for _, job := range running {
		job.Cancel()
	}
	for _, job := range running {
		select {
		case <-job.finished:
		case <-deadline:
			return
		}
	}
}
