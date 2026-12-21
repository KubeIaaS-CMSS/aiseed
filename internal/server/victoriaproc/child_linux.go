//go:build linux

package victoriaproc

import (
	"os/exec"
	"runtime"
	"syscall"
)

// Linux sends Pdeathsig when the creating OS thread dies. Keep that thread
// owned until Wait completes so ordinary caller/thread retirement cannot
// kill a healthy child. Abrupt server death then releases its storage lock.
func startChild(cmd *exec.Cmd, wait func()) error {
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		err := cmd.Start()
		started <- err
		if err == nil {
			wait()
		}
	}()
	return <-started
}
