//go:build !linux

package victoriaproc

import "os/exec"

func startChild(cmd *exec.Cmd, wait func()) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go wait()
	return nil
}
