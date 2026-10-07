//go:build !windows

package local

import (
	"os/exec"
	"syscall"
)

// A command gets a process group of its own, so that a timeout can take the
// whole tree with it and a detached program does not die with us.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killTree(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
