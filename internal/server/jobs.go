package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/dump"
	"dbpad/internal/jobs"
	"dbpad/internal/tools"
)

// eventThrottle coalesces job updates in the events stream.
const eventThrottle = 100 * time.Millisecond

// jobProblem is an error with the HTTP status it should be answered with.
type jobProblem struct {
	status  int
	message string
	// confirmationRequired marks the prod typed-confirmation refusal.
	confirmationRequired bool
}

func (problem *jobProblem) Error() string { return problem.message }

func writeProblem(w http.ResponseWriter, problem *jobProblem) {
	body := map[string]any{"message": problem.message}
	if problem.confirmationRequired {
		body["confirmationRequired"] = true
	}
	writeJSON(w, problem.status, body)
}

// postgresTarget resolves the profile into a connection target and reads the
// server's version number (on the explorer's own connection, which also
// proves the database is reachable before a program is started).
func (apiServer *server) postgresTarget(ctx context.Context, profile core.Profile, database string) (dump.Target, int, *jobProblem) {
	if profile.Kind != core.KindPostgres {
		return dump.Target{}, 0, &jobProblem{status: http.StatusBadRequest, message: "Dump restore and export are available for Postgres connections only."}
	}
	if database == "" {
		database = profile.Database
	}
	password := ""
	if apiServer.config.Passwords != nil {
		stored, err := apiServer.config.Passwords.Password(profile.ID)
		if err != nil {
			return dump.Target{}, 0, &jobProblem{status: http.StatusInternalServerError, message: "read password: " + err.Error()}
		}
		password = stored
	}
	target := dump.Target{Host: profile.Host, Port: profile.Port, User: profile.User, Database: database, Password: password, TLS: profile.TLS}
	if apiServer.config.Schemas == nil {
		return target, 0, &jobProblem{status: http.StatusInternalServerError, message: "the explorer is not available"}
	}
	schemaSource, err := apiServer.config.Schemas.SchemaSource(ctx, profile.ID, database)
	if err != nil {
		return target, 0, &jobProblem{status: http.StatusBadGateway, message: err.Error()}
	}
	versionSource, ok := schemaSource.(core.ServerVersionSource)
	if !ok {
		return target, 0, &jobProblem{status: http.StatusInternalServerError, message: "this connection cannot report its server version"}
	}
	versionNumber, err := versionSource.ServerVersionNumber(ctx)
	if err != nil {
		return target, 0, &jobProblem{status: http.StatusBadGateway, message: "read server version: " + err.Error()}
	}
	return target, versionNumber, nil
}

type restoreRequest struct {
	ProfileID         string `json:"profileId"`
	Database          string `json:"database"`
	FilePath          string `json:"filePath"`
	Format            string `json:"format"` // "" or "auto" detects
	SingleTransaction bool   `json:"singleTransaction"`
	StopOnError       bool   `json:"stopOnError"`
	NoOwner           bool   `json:"noOwner"`
	NoPrivileges      bool   `json:"noPrivileges"`
	Clean             bool   `json:"clean"`
	Jobs              int    `json:"jobs"`
	// ConfirmDatabase must equal Database for a prod profile.
	ConfirmDatabase string `json:"confirmDatabase"`
}

// POST /api/jobs/restore → { jobId, warnings }
func (apiServer *server) handleRestore(w http.ResponseWriter, r *http.Request) {
	var request restoreRequest
	if !decodeBody(w, r, &request) {
		return
	}
	profile, found := apiServer.config.ProfileByID(request.ProfileID)
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+request.ProfileID)
		return
	}
	if profile.Kind == core.KindPostgres && profile.ReadOnly {
		writeError(w, http.StatusForbidden, "This connection is read-only. Turn read-only off in the connection settings to restore a dump.")
		return
	}
	database := request.Database
	if database == "" {
		database = profile.Database
	}
	if profile.Prod && request.ConfirmDatabase != database {
		writeProblem(w, &jobProblem{
			status: http.StatusPreconditionRequired, confirmationRequired: true,
			message: fmt.Sprintf("This is a prod connection: type the database name %q to confirm the restore.", database),
		})
		return
	}
	if request.FilePath == "" {
		writeError(w, http.StatusBadRequest, "filePath is required")
		return
	}
	detected, err := dump.DetectFormat(request.FilePath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	format := detected
	if request.Format != "" && request.Format != "auto" {
		format = dump.Format(request.Format)
	}
	if format != dump.FormatPlain && format != dump.FormatCustom && format != dump.FormatTar && format != dump.FormatDirectory {
		writeError(w, http.StatusBadRequest, "unknown dump format "+request.Format)
		return
	}
	target, serverVersion, problem := apiServer.postgresTarget(r.Context(), profile, database)
	if problem != nil {
		writeProblem(w, problem)
		return
	}
	spec := dump.RestoreSpec{
		Tools: apiServer.discoverTools(r.Context()), Format: format, FilePath: request.FilePath, Target: target,
		SingleTransaction: request.SingleTransaction, StopOnError: request.StopOnError, NoOwner: request.NoOwner,
		NoPrivileges: request.NoPrivileges, Clean: request.Clean && format != dump.FormatPlain, Jobs: request.Jobs,
	}
	if err := spec.Validate(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var warnings []string
	if spec.SingleTransaction && !spec.StopOnError && format == dump.FormatPlain {
		warnings = append(warnings, "A single transaction cannot continue after an error, so stop-on-error was turned on.")
	}
	runner := spec.Tools.Psql
	if format != dump.FormatPlain {
		runner = spec.Tools.PgRestore
	}
	if runner.OlderThanServer(serverVersion) {
		serverMajor, _ := tools.ServerMajor(serverVersion)
		warnings = append(warnings, fmt.Sprintf("%s %s is older than the Postgres %s server; the restore may hit unsupported features.",
			filepath.Base(runner.Path), runner.Major, serverMajor))
	}
	title := fmt.Sprintf("Restore %s → %s · %s", filepath.Base(request.FilePath), profile.Name, database)
	job := apiServer.jobRegistry().Start("restore", title, func(ctx context.Context, job *jobs.Job) jobs.Result {
		for _, warning := range warnings {
			job.Log("warning: "+warning, false)
		}
		return spec.Run(ctx, job)
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": job.ID, "warnings": warnings})
}

type exportTable struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

type exportRequest struct {
	ProfileID    string        `json:"profileId"`
	Database     string        `json:"database"`
	Schemas      []string      `json:"schemas"`
	Tables       []exportTable `json:"tables"`
	Content      string        `json:"content"` // all | schema | data
	Format       string        `json:"format"`  // plain | custom
	NoOwner      bool          `json:"noOwner"`
	NoPrivileges bool          `json:"noPrivileges"`
	Inserts      bool          `json:"inserts"`
	Clean        bool          `json:"clean"`
	OutputPath   string        `json:"outputPath"`
}

// POST /api/jobs/export → { jobId }. pg_dump only reads, so read-only profiles may export.
func (apiServer *server) handleExport(w http.ResponseWriter, r *http.Request) {
	var request exportRequest
	if !decodeBody(w, r, &request) {
		return
	}
	profile, found := apiServer.config.ProfileByID(request.ProfileID)
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+request.ProfileID)
		return
	}
	if request.OutputPath == "" || !filepath.IsAbs(request.OutputPath) {
		writeError(w, http.StatusBadRequest, "outputPath must be an absolute path")
		return
	}
	if info, err := os.Stat(filepath.Dir(request.OutputPath)); err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "the output folder does not exist")
		return
	}
	database := request.Database
	if database == "" {
		database = profile.Database
	}
	target, serverVersion, problem := apiServer.postgresTarget(r.Context(), profile, database)
	if problem != nil {
		writeProblem(w, problem)
		return
	}
	toolSet := apiServer.discoverTools(r.Context())
	if toolSet.PgDump == nil {
		writeError(w, http.StatusUnprocessableEntity, tools.MissingMessage("pg_dump"))
		return
	}
	if err := tools.CheckDumpVersion(*toolSet.PgDump, serverVersion); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	spec := dump.ExportSpec{
		PgDump: *toolSet.PgDump, Target: target, Schemas: request.Schemas, Content: request.Content, Format: request.Format,
		NoOwner: request.NoOwner, NoPrivileges: request.NoPrivileges, Inserts: request.Inserts, Clean: request.Clean,
		OutputPath: request.OutputPath,
	}
	for _, table := range request.Tables {
		spec.Tables = append(spec.Tables, dump.TableRef{Schema: table.Schema, Name: table.Name})
	}
	if err := spec.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	title := fmt.Sprintf("Export %s · %s → %s", profile.Name, database, filepath.Base(request.OutputPath))
	job := apiServer.jobRegistry().Start("export", title, spec.Run)
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": job.ID})
}

func (apiServer *server) jobRegistry() *jobs.Registry { return apiServer.jobs }

// GET /api/jobs/{id}/events streams NDJSON:
//
//	{"type":"progress","bytesDone","bytesTotal","rowsDone"}
//	{"type":"log","lines":[...],"errorLines":N}   (new lines only; the first one replays the kept tail)
//	{"type":"done","exitCode","durationMs","errors","cancelled","rolledBack","message"}
//
// The first events are a snapshot, so a late subscriber sees the current state.
func (apiServer *server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	job, found := apiServer.jobRegistry().Get(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "unknown job")
		return
	}
	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	sink := newNDJSONSink(w, flusher)
	logCursor := 0
	first := true
	var lastProgress jobs.Progress
	for {
		snapshot := job.Snapshot(logCursor)
		if first || snapshot.Progress != lastProgress {
			if err := sink.writeLine(map[string]any{
				"type": "progress", "bytesDone": snapshot.Progress.BytesDone, "bytesTotal": snapshot.Progress.BytesTotal, "rowsDone": snapshot.Progress.RowsDone,
			}); err != nil {
				return
			}
			lastProgress = snapshot.Progress
		}
		if len(snapshot.NewLines) > 0 || first {
			if err := sink.writeLine(map[string]any{"type": "log", "lines": append([]string{}, snapshot.NewLines...), "errorLines": snapshot.ErrorLines}); err != nil {
				return
			}
		}
		logCursor, first = snapshot.LogCursor, false
		if snapshot.Result != nil {
			_ = sink.writeLine(map[string]any{
				"type": "done", "exitCode": snapshot.Result.ExitCode, "durationMs": snapshot.Result.DurationMs, "errors": snapshot.Result.Errors,
				"cancelled": snapshot.Result.Cancelled, "rolledBack": snapshot.Result.RolledBack, "message": snapshot.Result.Message,
			})
			return
		}
		select {
		case <-snapshot.Changed:
		case <-r.Context().Done():
			return
		}
		select {
		case <-time.After(eventThrottle):
		case <-r.Context().Done():
			return
		}
	}
}

// POST /api/jobs/{id}/cancel: SIGINT, then SIGKILL after 5 s (restore/export);
// 204 also for jobs that already finished.
func (apiServer *server) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	job, found := apiServer.jobRegistry().Get(r.PathValue("id"))
	if !found {
		writeError(w, http.StatusNotFound, "unknown job")
		return
	}
	job.Cancel()
	w.WriteHeader(http.StatusNoContent)
}

func newJobID() string {
	randomBytes := make([]byte, 8)
	_, _ = rand.Read(randomBytes)
	return hex.EncodeToString(randomBytes)
}

// POST /api/dump/inspect { path } → { format, sizeBytes, directory }: what the
// restore dialog shows after a file was chosen (plain SQL, custom archive, tar,
// directory archive), read from the first bytes of the file itself.
func (apiServer *server) handleDumpInspect(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	format, err := dump.DetectFormat(request.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Stat(request.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	size := info.Size()
	if info.IsDir() {
		size = 0
		_ = filepath.WalkDir(request.Path, func(_ string, entry os.DirEntry, walkErr error) error {
			if walkErr == nil && !entry.IsDir() {
				if entryInfo, infoErr := entry.Info(); infoErr == nil {
					size += entryInfo.Size()
				}
			}
			return nil
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"format": format, "sizeBytes": size, "directory": info.IsDir()})
}
