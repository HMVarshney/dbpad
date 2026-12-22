package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"dbpad/internal/core"
	"dbpad/internal/dataexport"
	"dbpad/internal/jobs"
	"dbpad/internal/sqlsplit"
)

// unlimitedRows lifts the row cap for "All rows" exports (the cap is only a
// grid protection; FETCH takes at most MaxInt32, hence the -1 for cap+1; rows still stream in batches straight to the file).
const unlimitedRows = math.MaxInt32 - 1

// validOutputPath checks a path chosen by a save dialog: absolute, existing folder.
func validOutputPath(path string) error {
	if path == "" || !filepath.IsAbs(path) {
		return errors.New("outputPath must be an absolute path")
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		return errors.New("the output folder does not exist")
	}
	return nil
}

// POST /api/files/write?path=<abs path> with the file content as the raw body
// (streamed to disk, no size cap). The path comes from the native save dialog;
// the file is written next to it and renamed, so a failed upload keeps the old file.
func (apiServer *server) handleFileWrite(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if err := validOutputPath(path); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	partialPath := path + ".dbpad-partial"
	file, err := os.OpenFile(partialPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	written, copyErr := io.Copy(file, r.Body)
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(partialPath)
		writeError(w, http.StatusInternalServerError, fmt.Sprint("write failed: ", errors.Join(copyErr, closeErr)))
		return
	}
	if err := os.Rename(partialPath, path); err != nil {
		_ = os.Remove(partialPath)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "bytes": written})
}

// isReadStatement reports statements that are safe to run a second time:
// "All rows" re-runs the result's SQL, so an INSERT … RETURNING or a
// ClickHouse INSERT … SELECT must not be repeated.
func isReadStatement(statement string, kind core.Kind) bool {
	dialect := sqlsplit.Postgres
	if kind == core.KindClickHouse {
		dialect = sqlsplit.ClickHouse
	}
	switch strings.ToUpper(sqlsplit.FirstKeyword(statement, dialect)) {
	case "SELECT", "VALUES", "TABLE":
		return !sqlsplit.ContainsKeyword(statement, dialect, "INTO")
	case "WITH":
		return !sqlsplit.ContainsKeyword(statement, dialect, "INSERT", "UPDATE", "DELETE", "MERGE", "INTO")
	case "SHOW", "DESCRIBE", "DESC", "EXISTS":
		return kind == core.KindClickHouse
	}
	return false
}

type exportDataRequest struct {
	SessionID        string            `json:"sessionId"`
	ProfileID        string            `json:"profileId"`
	Database         string            `json:"database"`
	SQL              string            `json:"sql"`
	Params           map[string]string `json:"params"`
	Format           string            `json:"format"`
	NullAsBackslashN bool              `json:"nullAsBackslashN"`
	TableName        string            `json:"tableName"`
	OutputPath       string            `json:"outputPath"`
}

// fileSink writes a result stream into a dataexport.Writer.
type fileSink struct {
	writer *dataexport.Writer
	job    *jobs.Job
}

func (sink *fileSink) Columns(columns []core.Column) error {
	names := make([]string, len(columns))
	for index, column := range columns {
		names[index] = column.Name
	}
	return sink.writer.Begin(names)
}

func (sink *fileSink) Rows(rowBatch [][]any) error {
	for _, row := range rowBatch {
		if err := sink.writer.Row(row); err != nil {
			return err
		}
	}
	sink.job.SetRows(sink.writer.RowsWritten())
	return nil
}

// POST /api/jobs/export-data → { jobId }
//
// "All rows" export: re-runs the result's exact SQL and parameters without the
// row cap on the tab's own session (so temp tables and an open transaction are
// visible) and streams the rows to outputPath. The tab is busy meanwhile. The
// job ID is the query ID, so cancel is the normal server-side cancel.
func (apiServer *server) handleExportData(w http.ResponseWriter, r *http.Request) {
	var request exportDataRequest
	if !decodeBody(w, r, &request) {
		return
	}
	if request.SessionID == "" || request.ProfileID == "" || request.SQL == "" {
		writeError(w, http.StatusBadRequest, "sessionId, profileId and sql are required")
		return
	}
	profile, found := apiServer.config.ProfileByID(request.ProfileID)
	if !found {
		writeError(w, http.StatusNotFound, "unknown profile: "+request.ProfileID)
		return
	}
	format := dataexport.Format(request.Format)
	if !dataexport.ValidFormat(format) {
		writeError(w, http.StatusBadRequest, "unknown format "+request.Format)
		return
	}
	if err := validOutputPath(request.OutputPath); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !isReadStatement(request.SQL, profile.Kind) {
		writeError(w, http.StatusUnprocessableEntity, "All rows re-runs the statement, so it is only offered for read statements (SELECT, WITH … SELECT, VALUES, TABLE). Export the loaded rows instead.")
		return
	}
	var boundParams map[string]any
	if len(request.Params) > 0 {
		boundParams = make(map[string]any, len(request.Params))
		for name, value := range request.Params {
			boundParams[name] = value
		}
	}
	dialect := dataexport.Postgres
	if profile.Kind == core.KindClickHouse {
		dialect = dataexport.ClickHouse
	}
	options := dataexport.Options{Format: format, NullAsBackslashN: request.NullAsBackslashN, TableName: request.TableName, Dialect: dialect}

	jobID := newJobID()
	title := fmt.Sprintf("Export rows → %s", filepath.Base(request.OutputPath))
	job := apiServer.jobRegistry().StartWithID(jobID, "export-data", title, func(ctx context.Context, job *jobs.Job) jobs.Result {
		return apiServer.runDataExport(ctx, job, request, boundParams, options)
	})
	job.OnCancel(func() { _ = apiServer.config.Runner.Cancel(context.Background(), jobID) })
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": job.ID})
}

func (apiServer *server) runDataExport(ctx context.Context, job *jobs.Job, request exportDataRequest, params map[string]any, options dataexport.Options) jobs.Result {
	partialPath := request.OutputPath + ".dbpad-partial"
	file, err := os.OpenFile(partialPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return jobs.Result{ExitCode: -1, Message: err.Error()}
	}
	buffered := bufio.NewWriterSize(file, 256<<10)
	writer := dataexport.NewWriter(buffered, options)
	sink := &fileSink{writer: writer, job: job}
	_, runError := apiServer.config.Runner.Run(ctx, request.SessionID, request.ProfileID, request.Database,
		core.QueryRequest{QueryID: job.ID, SQL: request.SQL, RowCap: unlimitedRows, Params: params}, sink)
	result := jobs.Result{}
	if runError == nil {
		runError = writer.End()
	}
	if runError == nil {
		runError = buffered.Flush()
	}
	if closeError := file.Close(); runError == nil {
		runError = closeError
	}
	switch {
	case errors.Is(runError, core.ErrCancelled):
		result.Cancelled, result.Message = true, "Cancelled."
	case runError != nil:
		result.ExitCode, result.Message = 1, runError.Error()
	}
	if result.Message == "" {
		if err := os.Rename(partialPath, request.OutputPath); err != nil {
			result.ExitCode, result.Message = 1, err.Error()
		}
	}
	if result.Message != "" {
		_ = os.Remove(partialPath)
	}
	job.SetRows(writer.RowsWritten())
	return result
}
