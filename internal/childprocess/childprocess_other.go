//go:build !windows

// Package childprocess holds what differs between systems when dbpad runs another program (psql, pg_dump).
package childprocess

import (
	"os"
	"os/exec"
)

// Executable is the file name of a program.
func Executable(programName string) string { return programName }

// Prepare is called before the program starts.
func Prepare(*exec.Cmd) {}

// Interrupt asks the program to stop.
func Interrupt(process *os.Process) error { return process.Signal(os.Interrupt) }
