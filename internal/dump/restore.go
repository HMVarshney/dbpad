package dump

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dbpad/internal/jobs"
	"dbpad/internal/tools"
)

// Format is the kind of dump file.
type Format string

const (
	FormatPlain     Format = "plain"
	FormatCustom    Format = "custom"
	FormatTar       Format = "tar"
	FormatDirectory Format = "directory"
)

// DetectFormat looks at the file itself: a folder is a directory archive,
// "PGDMP" starts a custom archive, a tar header marks tar, anything else is
// plain SQL.
func DetectFormat(path string) (Format, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		if _, err := os.Stat(filepath.Join(path, "toc.dat")); err != nil {
			return "", errors.New("this folder is not a pg_dump directory archive (no toc.dat)")
		}
		return FormatDirectory, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	header := make([]byte, 512)
	count, _ := io.ReadFull(file, header)
	header = header[:count]
	if strings.HasPrefix(string(header), "PGDMP") {
		return FormatCustom, nil
	}
	if len(header) >= 262 && string(header[257:262]) == "ustar" {
		return FormatTar, nil
	}
	return FormatPlain, nil
}

// RestoreSpec describes one restore.
type RestoreSpec struct {
	Tools             tools.Set
	Format            Format
	FilePath          string
	Target            Target
	SingleTransaction bool
	StopOnError       bool
	NoOwner           bool
	NoPrivileges      bool
	// Clean (--clean --if-exists) drops objects before recreating them; pg_restore only.
	Clean bool
	// Jobs is pg_restore's -j (custom and directory formats).
	Jobs int
}

// Validate checks option combinations that the programs reject or mishandle.
func (spec RestoreSpec) Validate() error {
	if spec.Jobs > 1 && spec.SingleTransaction {
		return errors.New("parallel jobs can't be combined with a single transaction")
	}
	if spec.Jobs > 1 && spec.Format != FormatCustom && spec.Format != FormatDirectory {
		return errors.New("parallel jobs work only for custom and directory dumps")
	}
	if spec.Format == FormatPlain && spec.Tools.Psql == nil {
		return errors.New(tools.MissingMessage("psql"))
	}
	if spec.Format != FormatPlain && spec.Tools.PgRestore == nil {
		return errors.New(tools.MissingMessage("pg_restore"))
	}
	return nil
}

// Command builds the program path and arguments (no secrets).
func (spec RestoreSpec) Command() (string, []string) {
	if spec.Format == FormatPlain {
		stopValue := "0"
		if spec.StopOnError || spec.SingleTransaction {
			stopValue = "1" // a single transaction cannot go on after an error
		}
		arguments := []string{"--no-psqlrc", "--quiet", "-v", "ON_ERROR_STOP=" + stopValue}
		if spec.SingleTransaction {
			arguments = append(arguments, "--single-transaction")
		}
		return spec.Tools.Psql.Path, append(arguments, connectionArguments(spec.Target)...)
	}
	arguments := append([]string{"--verbose"}, connectionArguments(spec.Target)...)
	if spec.StopOnError {
		arguments = append(arguments, "--exit-on-error")
	}
	if spec.SingleTransaction {
		arguments = append(arguments, "--single-transaction")
	}
	if spec.NoOwner {
		arguments = append(arguments, "--no-owner")
	}
	if spec.NoPrivileges {
		arguments = append(arguments, "--no-privileges")
	}
	if spec.Clean {
		arguments = append(arguments, "--clean", "--if-exists")
	}
	if spec.Jobs > 1 {
		arguments = append(arguments, "-j", strconv.Itoa(spec.Jobs))
	}
	if spec.feedsStdin() {
		return spec.Tools.PgRestore.Path, arguments
	}
	return spec.Tools.PgRestore.Path, append(arguments, spec.FilePath)
}

// feedsStdin is true when dbpad pipes the file in (byte progress): plain
// dumps and single-process custom/tar archives.
func (spec RestoreSpec) feedsStdin() bool {
	switch spec.Format {
	case FormatPlain:
		return true
	case FormatCustom, FormatTar:
		return spec.Jobs <= 1
	}
	return false
}

// Run restores in the foreground (the caller wraps it in a job).
func (spec RestoreSpec) Run(ctx context.Context, job *jobs.Job) jobs.Result {
	if err := spec.Validate(); err != nil {
		return jobs.Result{ExitCode: -1, Message: err.Error()}
	}
	path, arguments := spec.Command()
	job.Log("$ "+filepath.Base(path)+" "+strings.Join(arguments, " "), false)
	processSpec := processSpec{path: path, args: arguments, environment: Environment(os.Environ(), spec.Target, "dbpad-restore")}
	if spec.feedsStdin() {
		dumpFile, err := os.Open(spec.FilePath)
		if err != nil {
			return jobs.Result{ExitCode: -1, Message: err.Error()}
		}
		defer dumpFile.Close()
		processSpec.feed = dumpFile
	}
	exitCode, startError := runProcess(ctx, job, processSpec)
	result := jobs.Result{ExitCode: exitCode, Errors: job.ErrorLines(), Cancelled: ctx.Err() != nil}
	switch {
	case startError != nil:
		result.Message = startError.Error()
	case result.Cancelled:
		result.Message = "Cancelled."
		result.RolledBack = spec.SingleTransaction
	case exitCode != 0:
		result.Message = fmt.Sprintf("%s exited with code %d.", filepath.Base(path), exitCode)
		result.RolledBack = spec.SingleTransaction
	}
	return result
}
