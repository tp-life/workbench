//go:build windows

package connectors

import (
	"os/exec"
	"syscall"
)

// setProcAttr starts the child in a new process group. Windows has no SIGTERM for background
// processes: stop kills the process, and managed programs watch WORKBENCH_PARENT_PID to exit
// when the main process is gone.
func setProcAttr(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func termGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = c.Process.Kill()
	}
}

func killGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = c.Process.Kill()
	}
}
