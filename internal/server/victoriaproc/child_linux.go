//go:build linux

package victoriaproc

import "syscall"

func childProcessAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
