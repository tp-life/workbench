//go:build unix

package connectors

import (
	"os/exec"
	"syscall"
)

// setProcAttr puts the child in its own process group (so stop reaches its grandchildren) and,
// on Linux, asks the kernel to SIGTERM it when the main process dies.
func setProcAttr(c *exec.Cmd) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	platformProcAttr(attr)
	c.SysProcAttr = attr
}

func termGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
	}
}

func killGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}
