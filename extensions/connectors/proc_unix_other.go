//go:build unix && !linux

package connectors

import "syscall"

// platformProcAttr: no parent-death signal outside Linux; managed programs watch
// WORKBENCH_PARENT_PID (workbench-managed-v1) and the supervisor stops the process group.
func platformProcAttr(*syscall.SysProcAttr) {}
