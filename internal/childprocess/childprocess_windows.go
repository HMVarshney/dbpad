// Package childprocess holds what differs between systems when dbpad runs another program (psql, pg_dump).
package childprocess

import (
	"os"
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// Executable is the file name of a program.
func Executable(programName string) string { return programName + ".exe" }

// Prepare keeps a console window from flashing up; call it before the program starts.
func Prepare(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// Interrupt ends the program at once: Windows has no SIGINT to send to another process. The server rolls an open
// transaction back when the connection drops.
func Interrupt(process *os.Process) error { return process.Kill() }
