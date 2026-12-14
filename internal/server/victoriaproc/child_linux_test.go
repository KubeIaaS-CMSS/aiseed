//go:build linux

package victoriaproc

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestChildStopsWhenOwnerIsKilled(t *testing.T) {
	const ownerEnv = "VICTORIAPROC_OWNER_HELPER"
	if os.Getenv(ownerEnv) == "1" {
		p, err := Start(context.Background(), newOptions(t, nil))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("%d %d\n", p.current.cmd.Process.Pid, p.Port())
		select {}
	}
	owner := exec.Command(os.Args[0], "-test.run=^TestChildStopsWhenOwnerIsKilled$")
	owner.Env = append(os.Environ(), ownerEnv+"=1", "TMPDIR="+t.TempDir())
	output, err := owner.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	owner.Stderr = os.Stderr
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Process.Kill(); _ = owner.Wait() }()
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(output)
		if scanner.Scan() {
			ready <- scanner.Text()
		} else {
			ready <- ""
		}
	}()
	var pid, port int
	select {
	case line := <-ready:
		if _, err := fmt.Sscanf(line, "%d %d", &pid, &port); err != nil {
			t.Fatalf("owner did not report its healthy child: %q", line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("owner did not start its child")
	}
	child, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Kill()
	if !answersHealth(port) {
		t.Fatal("child was not healthy before killing its owner")
	}
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool { return !answersHealth(port) }, "child still serves after its owner was killed")
}
