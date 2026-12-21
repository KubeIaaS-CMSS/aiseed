package testenv

import (
	"aiseed.ai/aiseed/internal/agent/gpu"
	"aiseed.ai/aiseed/internal/agent/runtime"
	"aiseed.ai/aiseed/internal/proto"
	"context"
	"fmt"
	"strings"
	"sync"
)

// FakeProber is a deterministic, injectable GPU backend.
type FakeProber struct {
	mu                       sync.Mutex
	GPUs                     []proto.GPUInfo
	MetricsData              []gpu.Metric
	OnProbeHook              func(context.Context) ([]proto.GPUInfo, error, bool)
	AfterProbeHook           func([]proto.GPUInfo)
	OnMetricsHook            func(context.Context) ([]gpu.Metric, error, bool)
	AfterMetricsHook         func([]gpu.Metric)
	failures                 map[string]error
	VendorName               string
	FrameworkName            string
	FrameworkVersion         string
	GPUDriverName            string
	DisableRuntimeInjection  bool
	DeviceShareCalls         []int
	DeviceShareChanged       bool
	PartitionHardwareIDValue string
}

// Synthetic marks this prober as an in-process test backend. The agent must
// not run a host CUDA smoke check for its synthetic NVIDIA devices.
func (*FakeProber) Synthetic() bool { return true }

func NewFakeProber(g []proto.GPUInfo) *FakeProber {
	vendor := "nvidia"
	if len(g) > 0 && strings.TrimSpace(g[0].Vendor) != "" {
		vendor = g[0].Vendor
	}
	return &FakeProber{GPUs: g, VendorName: vendor, failures: map[string]error{}}
}
func (p *FakeProber) SetGPUs(g []proto.GPUInfo) {
	p.mu.Lock()
	p.GPUs = append([]proto.GPUInfo(nil), g...)
	p.mu.Unlock()
}
func (p *FakeProber) SetMetrics(m []gpu.Metric) {
	p.mu.Lock()
	p.MetricsData = append([]gpu.Metric(nil), m...)
	p.mu.Unlock()
}
func (p *FakeProber) Vendor() string                     { return p.VendorName }
func (p *FakeProber) Available() bool                    { return true }
func (p *FakeProber) RuntimeSmoke(context.Context) error { return nil }
func (p *FakeProber) Framework(context.Context) (string, string) {
	return p.FrameworkName, p.FrameworkVersion
}
func (p *FakeProber) EnsureDeviceShare(_ context.Context, index int) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.DeviceShareCalls = append(p.DeviceShareCalls, index)
	return p.DeviceShareChanged, nil
}
func (p *FakeProber) PartitionHardwareID(context.Context, int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.PartitionHardwareIDValue
}
func (p *FakeProber) ShareCalls() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int(nil), p.DeviceShareCalls...)
}
func (p *FakeProber) OnProbe(h func(context.Context) ([]proto.GPUInfo, error, bool)) {
	p.mu.Lock()
	p.OnProbeHook = h
	p.mu.Unlock()
}
func (p *FakeProber) AfterProbe(h func([]proto.GPUInfo)) {
	p.mu.Lock()
	p.AfterProbeHook = h
	p.mu.Unlock()
}
func (p *FakeProber) OnMetrics(h func(context.Context) ([]gpu.Metric, error, bool)) {
	p.mu.Lock()
	p.OnMetricsHook = h
	p.mu.Unlock()
}
func (p *FakeProber) AfterMetrics(h func([]gpu.Metric)) {
	p.mu.Lock()
	p.AfterMetricsHook = h
	p.mu.Unlock()
}
func (p *FakeProber) FailNext(method string, err error) {
	p.mu.Lock()
	p.failures[method] = err
	p.mu.Unlock()
}

// ResetHooks releases simulator callbacks and one-shot failures at test
// cleanup. The mutex also makes it safe if a collector call is finishing.
func (p *FakeProber) ResetHooks() {
	p.mu.Lock()
	p.OnProbeHook = nil
	p.AfterProbeHook = nil
	p.OnMetricsHook = nil
	p.AfterMetricsHook = nil
	p.failures = map[string]error{}
	p.mu.Unlock()
}
func (p *FakeProber) fail(method string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.failures[method]
	delete(p.failures, method)
	return err
}
func (p *FakeProber) Probe(ctx context.Context) ([]proto.GPUInfo, error) {
	if err := p.fail("Probe"); err != nil {
		return nil, err
	}
	p.mu.Lock()
	h, after, g := p.OnProbeHook, p.AfterProbeHook, append([]proto.GPUInfo(nil), p.GPUs...)
	p.mu.Unlock()
	if h != nil {
		if out, err, ok := h(ctx); ok {
			if after != nil {
				after(out)
			}
			return out, err
		}
	}
	if after != nil {
		after(g)
	}
	return g, nil
}
func (p *FakeProber) DriverVersion(context.Context) string {
	if p.GPUDriverName != "" {
		return p.GPUDriverName
	}
	return "fake"
}
func (p *FakeProber) Topology(context.Context) string { return "" }
func (p *FakeProber) Metrics(ctx context.Context) ([]gpu.Metric, error) {
	return p.metrics(ctx)
}
func (p *FakeProber) metrics(ctx context.Context) ([]gpu.Metric, error) {
	if err := p.fail("Metrics"); err != nil {
		return nil, err
	}
	p.mu.Lock()
	hook, after, data := p.OnMetricsHook, p.AfterMetricsHook, append([]gpu.Metric(nil), p.MetricsData...)
	p.mu.Unlock()
	if hook != nil {
		if out, err, handled := hook(ctx); handled {
			if after != nil {
				after(out)
			}
			return out, err
		}
	}
	if after != nil {
		after(data)
	}
	return data, nil
}
func (p *FakeProber) RuntimeInjection(indexes []int) gpu.RuntimeInjection {
	if p.DisableRuntimeInjection {
		return gpu.RuntimeInjection{}
	}
	visible := make([]string, len(indexes))
	for i, index := range indexes {
		visible[i] = fmt.Sprint(index)
	}
	switch strings.ToLower(strings.TrimSpace(p.VendorName)) {
	case "ascend", "huawei":
		compact := make([]string, len(indexes))
		for i := range compact {
			compact[i] = fmt.Sprint(i)
		}
		return gpu.RuntimeInjection{Env: map[string]string{
			"ASCEND_VISIBLE_DEVICES": strings.Join(visible, ","), "ASCEND_RT_VISIBLE_DEVICES": strings.Join(compact, ","), "NPU_VISIBLE_DEVICES": strings.Join(compact, ","),
		},
			Grant: runtime.DeviceGrant{RuntimeClass: "ascend"}}
	case "ppu", "t-head", "thead":
		devices := []runtime.Device{{Path: "/dev/alixpu", Access: runtime.DeviceAccessAll}, {Path: "/dev/alixpu_ctl", Access: runtime.DeviceAccessAll}}
		compact := make([]string, len(indexes))
		for i := range compact {
			compact[i] = fmt.Sprint(i)
			devices = append(devices, runtime.Device{Path: fmt.Sprintf("/dev/alixpu_ppu%d", indexes[i]), Access: runtime.DeviceAccessAll})
		}
		return gpu.RuntimeInjection{Env: map[string]string{"NVIDIA_VISIBLE_DEVICES": "void", "CUDA_VISIBLE_DEVICES": strings.Join(compact, ",")}, Grant: runtime.DeviceGrant{Devices: devices}}
	default:
		return gpu.RuntimeInjection{}
	}
}
