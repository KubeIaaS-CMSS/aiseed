//go:build docker

package l3

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/agent/runtime"
	dockerdrv "aiseed.ai/aiseed/internal/agent/runtime/docker"
)

// A real Docker daemon takes the limits the driver writes and holds the
// container to them: memory and swap equal (no swap on top), CPU as a quota.
// The daemon on this host says it can, through the same probe the agent's
// hello uses.
//
//	go test -tags=docker ./test/l3 -run TestDockerContainerTakesTheResourceLimits -v
func TestDockerContainerTakesTheResourceLimits(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		skipDocker(t, err)
	}
	_, file, _, _ := goruntime.Caller(0)
	if err := ensureFakeImage(t, filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))); err != nil {
		if os.Getenv("AISEED_TEST_STRICT") == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	driver := dockerdrv.New()
	ctx := context.Background()
	if err := driver.ProbeResourceLimits(ctx); err != nil {
		t.Fatalf("this host's docker cannot enforce limits: %v", err)
	}
	name := "aiseed-l3-limits-" + filepath.Base(t.TempDir())
	t.Cleanup(func() { _ = driver.Remove(context.Background(), name) })
	model := t.TempDir()
	if err := os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"model_type":"llama"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.Run(ctx, runtime.WorkloadSpec{
		// Host networking: the test reads the container's limits, not its
		// network, so it does not depend on the daemon's default bridge.
		Name: name, Image: "aiseed/fake-engine:test", Cmd: []string{"--model", "/model", "--port", "0"}, HostNetwork: true,
		Mounts:    []runtime.Mount{{Source: model, Target: "/model", ReadOnly: true}},
		Resources: runtime.ResourceLimits{CPUMillis: 1500, MemoryBytes: 256 << 20},
	}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "inspect", "--format", "{{json .HostConfig}}", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	var host struct {
		Memory, MemorySwap, NanoCpus int64
	}
	if err := json.Unmarshal(out, &host); err != nil {
		t.Fatal(err)
	}
	if host.Memory != 256<<20 || host.MemorySwap != 256<<20 || host.NanoCpus != 1_500_000_000 {
		t.Fatalf("host config = %+v, want memory and swap 268435456, 1.5 CPUs", host)
	}
	pidRaw, err := exec.Command("docker", "inspect", "--format", "{{.State.Pid}}", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidRaw)))
	if err != nil || pid <= 0 {
		t.Fatalf("container did not stay running: pid=%s err=%v", pidRaw, err)
	}
	assertContainerKernelLimits(t, pid)
}

// Read the running container's kernel limits from its host cgroup on cgroup v2.
// On cgroup v1, read the mount through the container's mount namespace.
// This needs the test to run on the Linux daemon host with /proc access; it
// cannot be replaced by a successful Docker inspect response.
func assertContainerKernelLimits(t *testing.T, pid int) {
	t.Helper()
	procCgroup, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	if err != nil {
		t.Fatalf("cannot read /proc/%d/cgroup: %v", pid, err)
	}
	root := filepath.Join("/proc", strconv.Itoa(pid), "root/sys/fs/cgroup")
	for _, line := range strings.Split(strings.TrimSpace(string(procCgroup)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) == 3 && parts[1] == "" && parts[2] != "" {
			root = filepath.Join("/sys/fs/cgroup", parts[2])
			break
		}
	}
	read := func(paths ...string) string {
		t.Helper()
		var last error
		for _, name := range paths {
			raw, err := os.ReadFile(filepath.Join(root, name))
			if err == nil {
				return strings.TrimSpace(string(raw))
			}
			last = err
		}
		t.Fatalf("cannot read the running container's cgroup %v: %v", paths, last)
		return ""
	}
	var quota, period, memory, swap string
	if _, err := os.Stat(filepath.Join(root, "cpu.max")); err == nil {
		cpu := strings.Fields(read("cpu.max"))
		if len(cpu) != 2 {
			t.Fatalf("cpu.max=%q", cpu)
		}
		quota, period = cpu[0], cpu[1]
		memory, swap = read("memory.max"), read("memory.swap.max")
		if memory != "268435456" || swap != "0" {
			t.Fatalf("kernel memory.max=%s memory.swap.max=%s", memory, swap)
		}
		t.Logf("kernel cgroup2 cpu.max=%s %s memory.max=%s memory.swap.max=%s", quota, period, memory, swap)
	} else {
		quota = read("cpu/cpu.cfs_quota_us", "cpu,cpuacct/cpu.cfs_quota_us", "cpuacct,cpu/cpu.cfs_quota_us")
		period = read("cpu/cpu.cfs_period_us", "cpu,cpuacct/cpu.cfs_period_us", "cpuacct,cpu/cpu.cfs_period_us")
		memory, swap = read("memory/memory.limit_in_bytes"), read("memory/memory.memsw.limit_in_bytes")
		if memory != "268435456" || swap != memory {
			t.Fatalf("kernel memory.limit=%s memory.memsw.limit=%s", memory, swap)
		}
		t.Logf("kernel cgroup1 quota=%s period=%s memory.limit=%s memory.memsw.limit=%s", quota, period, memory, swap)
	}
	q, qerr := strconv.ParseInt(quota, 10, 64)
	p, perr := strconv.ParseInt(period, 10, 64)
	if qerr != nil || perr != nil || p <= 0 || q != p*3/2 {
		t.Fatalf("kernel CPU quota=%q period=%q, expected 1.5 CPUs", quota, period)
	}
}
