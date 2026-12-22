package dump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dbpad/internal/jobs"
	"dbpad/internal/tools"
)

// TableRef names one table to export.
type TableRef struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

// ExportSpec describes one pg_dump run.
type ExportSpec struct {
	PgDump  tools.Tool
	Target  Target
	Schemas []string   // -n; empty with no Tables = the whole database
	Tables  []TableRef // -t
	// Content is "all" (schema + data), "schema" (-s) or "data" (-a).
	Content string
	// Format is "plain" or "custom".
	Format       string
	NoOwner      bool
	NoPrivileges bool
	Inserts      bool
	Clean        bool
	OutputPath   string
}

// quotePattern protects an identifier from pg_dump's pattern rules (case
// folding, '*', '?', '.').
func quotePattern(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// Validate checks the spec.
func (spec ExportSpec) Validate() error {
	if spec.OutputPath == "" {
		return errors.New("an output file is required")
	}
	switch spec.Content {
	case "all", "schema", "data":
	default:
		return fmt.Errorf("unknown content %q", spec.Content)
	}
	switch spec.Format {
	case "plain", "custom":
	default:
		return fmt.Errorf("unknown format %q", spec.Format)
	}
	if len(spec.Schemas) > 0 && len(spec.Tables) > 0 {
		return errors.New("choose schemas or tables, not both")
	}
	return nil
}

// Command builds the arguments (no secrets); output goes to stdout.
func (spec ExportSpec) Command() (string, []string) {
	arguments := connectionArguments(spec.Target)
	arguments = append(arguments, "--strict-names")
	if spec.Format == "custom" {
		arguments = append(arguments, "-Fc")
	} else {
		arguments = append(arguments, "-Fp")
	}
	switch spec.Content {
	case "schema":
		arguments = append(arguments, "-s")
	case "data":
		arguments = append(arguments, "-a")
	}
	for _, schema := range spec.Schemas {
		arguments = append(arguments, "-n", quotePattern(schema))
	}
	for _, table := range spec.Tables {
		arguments = append(arguments, "-t", quotePattern(table.Schema)+"."+quotePattern(table.Name))
	}
	if spec.NoOwner {
		arguments = append(arguments, "--no-owner")
	}
	if spec.NoPrivileges {
		arguments = append(arguments, "--no-privileges")
	}
	if spec.Inserts {
		arguments = append(arguments, "--inserts")
	}
	if spec.Clean {
		arguments = append(arguments, "--clean", "--if-exists")
	}
	return spec.PgDump.Path, arguments
}

// Run dumps into OutputPath. The output is written next to it and renamed on
// success, so a failed or cancelled export never leaves a half file under the
// final name.
func (spec ExportSpec) Run(ctx context.Context, job *jobs.Job) jobs.Result {
	if err := spec.Validate(); err != nil {
		return jobs.Result{ExitCode: -1, Message: err.Error()}
	}
	path, arguments := spec.Command()
	job.Log("$ "+filepath.Base(path)+" "+strings.Join(arguments, " "), false)
	partialPath := spec.OutputPath + ".dbpad-partial"
	outputFile, err := os.OpenFile(partialPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return jobs.Result{ExitCode: -1, Message: err.Error()}
	}
	exitCode, startError := runProcess(ctx, job, processSpec{
		path: path, args: arguments, environment: Environment(os.Environ(), spec.Target, "dbpad-export"),
		output: &countingWriter{destination: outputFile, job: job},
	})
	closeError := outputFile.Close()
	result := jobs.Result{ExitCode: exitCode, Errors: job.ErrorLines(), Cancelled: ctx.Err() != nil}
	switch {
	case startError != nil:
		result.Message = startError.Error()
	case result.Cancelled:
		result.Message = "Cancelled."
	case exitCode != 0:
		result.Message = fmt.Sprintf("pg_dump exited with code %d.", exitCode)
	case closeError != nil:
		result.ExitCode, result.Message = -1, closeError.Error()
	}
	if result.Message != "" {
		_ = os.Remove(partialPath)
		return result
	}
	if err := os.Rename(partialPath, spec.OutputPath); err != nil {
		_ = os.Remove(partialPath)
		result.ExitCode, result.Message = -1, err.Error()
	}
	return result
}
