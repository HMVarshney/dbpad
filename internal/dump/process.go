// Package dump runs the real psql / pg_restore / pg_dump programs for dump
// restore and export. dbpad never parses dump files itself; it only feeds
// them to the programs, tracks progress and collects their messages.
package dump

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"dbpad/internal/childprocess"
	"dbpad/internal/jobs"
)

// Target is the database a dump program connects to.
type Target struct {
	Host     string
	Port     int
	User     string
	Database string
	// Password goes to the child through PGPASSWORD only, never argv or logs.
	Password string
	TLS      bool
}

// killDelay is how long a process gets to react to SIGINT before SIGKILL.
const killDelay = 5 * time.Second

// maxLogLineBytes truncates absurdly long program messages.
const maxLogLineBytes = 4000

// Environment returns the child environment: the parent's, minus every PG*
// variable (PGSERVICE, PGOPTIONS, PGPASSFILE … must not redirect the
// connection), plus dbpad's own.
func Environment(parent []string, target Target, applicationName string) []string {
	environment := make([]string, 0, len(parent)+6)
	for _, entry := range parent {
		if !strings.HasPrefix(entry, "PG") {
			environment = append(environment, entry)
		}
	}
	sslMode := "prefer"
	if target.TLS {
		sslMode = "require"
	}
	environment = append(environment, "PGSSLMODE="+sslMode, "PGAPPNAME="+applicationName, "PGCONNECT_TIMEOUT=10")
	if target.Password != "" {
		environment = append(environment, "PGPASSWORD="+target.Password)
	}
	return environment
}

var simpleDatabaseName = regexp.MustCompile(`^[A-Za-z0-9_.$][A-Za-z0-9_.$-]*$`)

// databaseArgument is the value for -d. A name that libpq could read as a
// connection string (contains '=', spaces, quotes, starts with '-' …) is
// wrapped as dbname='…' so it stays a plain database name.
func databaseArgument(database string) string {
	if simpleDatabaseName.MatchString(database) && !strings.HasPrefix(database, "postgres") {
		return database
	}
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(database)
	return "dbname='" + escaped + "'"
}

func connectionArguments(target Target) []string {
	port := target.Port
	if port == 0 {
		port = 5432
	}
	return []string{"-h", target.Host, "-p", strconv.Itoa(port), "-U", target.User, "-d", databaseArgument(target.Database)}
}

var errorLinePattern = regexp.MustCompile(`^(psql:[^:]*:\d+: )?(ERROR|FATAL):|^pg_(restore|dump): error:`)

// IsErrorLine reports a program message that counts as an error.
func IsErrorLine(line string) bool { return errorLinePattern.MatchString(line) }

// lineWriter splits program output into log lines.
type lineWriter struct {
	job     *jobs.Job
	pending []byte
	mutex   sync.Mutex
}

func (writer *lineWriter) Write(data []byte) (int, error) {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	writer.pending = append(writer.pending, data...)
	for {
		newline := bytes.IndexByte(writer.pending, 0x0a)
		if newline < 0 {
			break
		}
		writer.emit(string(writer.pending[:newline]))
		writer.pending = writer.pending[newline+1:]
	}
	if len(writer.pending) > 4*maxLogLineBytes {
		writer.emit(string(writer.pending))
		writer.pending = nil
	}
	return len(data), nil
}

func (writer *lineWriter) emit(line string) {
	line = strings.TrimRight(line, "\r")
	if line == "" {
		return
	}
	if len(line) > maxLogLineBytes {
		line = line[:maxLogLineBytes] + "…"
	}
	writer.job.Log(line, IsErrorLine(line))
}

func (writer *lineWriter) flush() {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	if len(writer.pending) > 0 {
		writer.emit(string(writer.pending))
		writer.pending = nil
	}
}

// countingWriter counts the bytes written to its destination.
type countingWriter struct {
	destination io.Writer
	job         *jobs.Job
	written     int64
}

func (writer *countingWriter) Write(data []byte) (int, error) {
	written, err := writer.destination.Write(data)
	writer.written += int64(written)
	writer.job.SetBytes(writer.written, 0)
	return written, err
}

type processSpec struct {
	path        string
	args        []string
	environment []string
	// feed, when set, is streamed to the program's stdin; its size is the progress total.
	feed *os.File
	// output, when set, receives stdout (pg_dump); otherwise stdout is discarded.
	output io.Writer
}

// runProcess starts the program and waits for it. Cancelling ctx sends SIGINT,
// then SIGKILL after killDelay. stdin is never closed while the program is
// alive and the job is cancelled: with --single-transaction a clean EOF would
// make psql COMMIT a half-fed dump.
func runProcess(ctx context.Context, job *jobs.Job, spec processSpec) (exitCode int, startError error) {
	command := exec.CommandContext(ctx, spec.path, spec.args...)
	command.Env = spec.environment
	childprocess.Prepare(command)
	command.Cancel = func() error { return childprocess.Interrupt(command.Process) }
	command.WaitDelay = killDelay
	stderrWriter := &lineWriter{job: job}
	command.Stderr = stderrWriter
	command.Stdout = spec.output // nil discards

	var pipeWriter *os.File
	if spec.feed != nil {
		pipeReader, writer, err := os.Pipe()
		if err != nil {
			return -1, err
		}
		pipeWriter = writer
		command.Stdin = pipeReader
		defer pipeReader.Close()
	}
	if err := command.Start(); err != nil {
		if pipeWriter != nil {
			_ = pipeWriter.Close()
		}
		return -1, err
	}
	feedDone := make(chan struct{})
	if spec.feed != nil {
		var total int64
		if info, err := spec.feed.Stat(); err == nil {
			total = info.Size()
		}
		go func() {
			defer close(feedDone)
			feedStdin(ctx, job, spec.feed, pipeWriter, total)
		}()
	} else {
		close(feedDone)
	}
	waitError := command.Wait()
	if pipeWriter != nil {
		_ = pipeWriter.Close() // unblocks a feed write; the program is gone
	}
	<-feedDone
	stderrWriter.flush()
	if command.ProcessState != nil {
		return command.ProcessState.ExitCode(), nil
	}
	return -1, waitError
}

// feedStdin copies the file into the pipe. It closes the pipe (EOF for the
// program) only after the whole file went through; on cancel or a write error
// it leaves the pipe open for runProcess to close once the program exited.
func feedStdin(ctx context.Context, job *jobs.Job, source *os.File, pipeWriter *os.File, total int64) {
	buffer := make([]byte, 256<<10)
	var done int64
	for {
		if ctx.Err() != nil {
			return
		}
		count, readErr := source.Read(buffer)
		if count > 0 {
			if _, err := pipeWriter.Write(buffer[:count]); err != nil {
				return // the program exited; its exit code explains why
			}
			done += int64(count)
			job.SetBytes(done, total)
		}
		if readErr != nil {
			if readErr == io.EOF {
				_ = pipeWriter.Close()
			}
			return
		}
	}
}
