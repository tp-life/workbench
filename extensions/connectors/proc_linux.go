//go:build linux

package connectors

import "syscall"

// platformProcAttr: the child gets SIGTERM when the main process dies (no orphan after a crash).
func platformProcAttr(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGTERM }
