// Package platformmetrics is the vocabulary of the time series the platform
// measures itself: GPUs and dGPU slices, hosts and their networks, the KV
// disk tier, benchmark points and the gateway's operational counters. It sits
// beside inferencemetrics, which names what engines and the gateway report
// about inference; together they are every series the server stores and the
// catalog GET /api/v1/monitor/metrics answers. ExportedDefinitions separately
// names scrape-only families that are not ingested into that stored catalog.
//
// Like inferencemetrics it is a leaf: the agent's collectors and the server
// share it, so it imports nothing from the rest of the repository. A series
// a producer writes, or the server or UI queries, must be listed here or in
// inferencemetrics; TestEveryMetricLiteralIsRegistered enforces that.
package platformmetrics

import "sort"

// Source groups series by what measures them.
type Source string

const (
	SourceGPU          Source = "gpu"           // the agent's GPU probes (nvidia-smi, DCGM and the vendor tools)
	SourceDGPU         Source = "dgpu"          // a dGPU slice's own accounting
	SourceNode         Source = "node"          // the host: CPU, memory, disks
	SourceNetwork      Source = "network"       // the host's interfaces, NICs and RDMA ports
	SourceKVDisk       Source = "kv_disk"       // an engine's KV cache disk tier
	SourceBenchmark    Source = "benchmark"     // benchmark points, written by the server
	SourcePeerTransfer Source = "peer_transfer" // server-coordinated peer transfers
	SourceGateway      Source = "gateway"       // the gateway's operational counters
	SourcePlugin       Source = "plugin"        // the plugin host's scrape-only operational metrics
)

// Kind is how a value behaves over time.
type Kind string

const (
	Gauge     Kind = "gauge"     // a level, read as is
	Counter   Kind = "counter"   // monotonically increasing; read as a rate
	Histogram Kind = "histogram" // a Prometheus histogram family with bucket, sum and count samples
)

// Definition is one stored series or exported Prometheus family. Definitions
// lists stored series; ExportedDefinitions lists scrape-only families.
type Definition struct {
	Series string
	Source Source
	Kind   Kind
	// Unit is what one unit of the value is.
	Unit string
	// Labels are the label keys every sample carries (some samples carry
	// more, such as deployment on per-instance series). Series the server
	// stores itself carry node="server"; scrape-only families declare their
	// actual labels and need not have a node label.
	Labels []string
	// Description says what the value measures, in English.
	Description string
}

var gpuLabels = []string{"node", "gpu", "gpu_uuid", "vendor"}

var definitions = []Definition{
	{"aiseed_peer_relay_active", SourcePeerTransfer, Gauge, "transfers", []string{"node"}, "Active relay leases in this server process."},
	{"aiseed_peer_relay_rate_waiting", SourcePeerTransfer, Gauge, "transfers", []string{"node"}, "Active relay transfers currently waiting for byte budget."},
	{"aiseed_peer_relay_rate_limit_bytes_per_second", SourcePeerTransfer, Gauge, "bytes_per_second", []string{"node"}, "Server process aggregate encrypted relay byte limit."},
	{"aiseed_peer_relay_bytes_total", SourcePeerTransfer, Counter, "bytes", []string{"node", "direction"}, "Actual encrypted bytes written by this server, counted once per direction."},
	{"aiseed_peer_relay_rate_wait_seconds_total", SourcePeerTransfer, Counter, "seconds", []string{"node"}, "Union of concurrent byte-budget wait times per relay, summed across transfers."},
	{"aiseed_peer_transfers_total", SourcePeerTransfer, Counter, "transfers", []string{"node", "outcome"}, "Peer copy attempts by coordinator outcome; peer_confirmed requires validated archive confirmation."},
	{"aiseed_peer_probes_total", SourcePeerTransfer, Counter, "probes", []string{"node", "outcome"}, "Connectivity probes, separate from archive transfers."},
	{"aiseed_gpu_utilization", SourceGPU, Gauge, "percent", gpuLabels, "Share of time the GPU's compute engines were busy over the last sample period (0-100)."},
	{"aiseed_gpu_memory_used_bytes", SourceGPU, Gauge, "bytes", gpuLabels, "Device memory in use on the GPU, by every process. On a unified-memory GPU whose driver reports none, the host memory in use."},
	{"aiseed_gpu_memory_total_bytes", SourceGPU, Gauge, "bytes", gpuLabels, "Device memory the GPU has. On a unified-memory GPU whose driver reports none, the host's memory."},
	{"aiseed_gpu_memory_bandwidth_utilization", SourceGPU, Gauge, "percent", gpuLabels, "Share of time device memory was being read or written (0-100)."},
	{"aiseed_gpu_temperature_celsius", SourceGPU, Gauge, "celsius", gpuLabels, "GPU core temperature."},
	{"aiseed_gpu_power_watts", SourceGPU, Gauge, "watts", gpuLabels, "GPU power draw."},
	{"aiseed_gpu_fan_speed_percent", SourceGPU, Gauge, "percent", gpuLabels, "GPU fan speed as a share of its maximum; absent on passively cooled cards."},
	{"aiseed_gpu_sm_clock_mhz", SourceGPU, Gauge, "megahertz", gpuLabels, "Current SM clock."},
	{"aiseed_gpu_sm_clock_max_mhz", SourceGPU, Gauge, "megahertz", gpuLabels, "Maximum SM clock; a current clock well below it with throttle reasons set means the GPU is being held back."},
	{"aiseed_gpu_throttle_reasons", SourceGPU, Gauge, "bitmask", gpuLabels, "nvidia-smi clock event (throttle) reasons as a bitmask; 0 means none."},
	{"aiseed_gpu_sm_active", SourceGPU, Gauge, "ratio", gpuLabels, "DCGM: fraction of time at least one warp was active on an SM, averaged over SMs (0-1)."},
	{"aiseed_gpu_sm_occupancy", SourceGPU, Gauge, "ratio", gpuLabels, "DCGM: fraction of resident warps relative to the SM maximum (0-1)."},
	{"aiseed_gpu_tensor_active", SourceGPU, Gauge, "ratio", gpuLabels, "DCGM: fraction of cycles the tensor cores were active (0-1)."},
	{"aiseed_gpu_pcie_rx_bytes_per_sec", SourceGPU, Gauge, "bytes_per_second", gpuLabels, "PCIe traffic into the GPU."},
	{"aiseed_gpu_pcie_tx_bytes_per_sec", SourceGPU, Gauge, "bytes_per_second", gpuLabels, "PCIe traffic out of the GPU."},

	{"aiseed_dgpu_memory_used_bytes", SourceDGPU, Gauge, "bytes", []string{"node", "gpu", "instance"}, "Device memory a dGPU slice's instance uses on one GPU, as the slice accounts it."},
	{"aiseed_dgpu_sm_util", SourceDGPU, Gauge, "percent", []string{"node", "gpu", "instance"}, "SM utilization a dGPU slice's instance gets on one GPU (0-100)."},

	{"aiseed_node_cpu_busy_percent", SourceNode, Gauge, "percent", []string{"node"}, "Share of CPU time the host spent not idle, over all cores (0-100)."},
	{"aiseed_node_mem_used_bytes", SourceNode, Gauge, "bytes", []string{"node"}, "Host memory in use (total minus available)."},
	{"aiseed_node_mem_total_bytes", SourceNode, Gauge, "bytes", []string{"node"}, "Host memory."},
	{"aiseed_node_disk_read_bytes_per_sec", SourceNode, Gauge, "bytes_per_second", []string{"node", "device"}, "Reads from one block device."},
	{"aiseed_node_disk_write_bytes_per_sec", SourceNode, Gauge, "bytes_per_second", []string{"node", "device"}, "Writes to one block device."},

	{"aiseed_node_net_rx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node"}, "Traffic received over all the host's interfaces."},
	{"aiseed_node_net_tx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node"}, "Traffic sent over all the host's interfaces."},
	{"aiseed_node_nic_rx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node", "iface"}, "Traffic received on one NIC."},
	{"aiseed_node_nic_tx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node", "iface"}, "Traffic sent on one NIC."},
	{"aiseed_node_nic_errors_per_sec", SourceNetwork, Gauge, "events_per_second", []string{"node", "iface", "kind"}, "Errors or drops of one kind on one NIC."},
	{"aiseed_node_rdma_rx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node", "hca"}, "Traffic received on one RDMA port."},
	{"aiseed_node_rdma_tx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node", "hca"}, "Traffic sent on one RDMA port."},
	{"aiseed_node_rdma_events_per_sec", SourceNetwork, Gauge, "events_per_second", []string{"node", "hca", "counter"}, "One RDMA port error or congestion counter's rate (counter names it)."},
	{"aiseed_node_role_rx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node", "role"}, "Traffic received on the network a role (serving, management, storage...) is bound to."},
	{"aiseed_node_role_tx_bytes_per_sec", SourceNetwork, Gauge, "bytes_per_second", []string{"node", "role"}, "Traffic sent on the network a role is bound to."},

	{"aiseed_kv_disk_used_bytes", SourceKVDisk, Gauge, "bytes", []string{"node", "instance", "engine"}, "Space an instance's KV cache disk tier uses."},
	{"aiseed_kv_disk_limit_bytes", SourceKVDisk, Gauge, "bytes", []string{"node", "instance", "engine"}, "Space an instance's KV cache disk tier may use."},

	{"aiseed_bench_output_tput", SourceBenchmark, Gauge, "tokens_per_second", []string{"benchmark", "point", "node"}, "A benchmark point's output token throughput."},
	{"aiseed_bench_total_tput", SourceBenchmark, Gauge, "tokens_per_second", []string{"benchmark", "point", "node"}, "A benchmark point's input plus output token throughput."},
	{"aiseed_bench_request_tput", SourceBenchmark, Gauge, "requests_per_second", []string{"benchmark", "point", "node"}, "A benchmark point's completed requests per second."},
	{"aiseed_bench_ttft_p50_ms", SourceBenchmark, Gauge, "milliseconds", []string{"benchmark", "point", "node"}, "A benchmark point's median time to first token."},
	{"aiseed_bench_tpot_p50_ms", SourceBenchmark, Gauge, "milliseconds", []string{"benchmark", "point", "node"}, "A benchmark point's median time per output token."},
	{"aiseed_bench_latency_p99_ms", SourceBenchmark, Gauge, "milliseconds", []string{"benchmark", "point", "node"}, "A benchmark point's 99th percentile request latency."},

	{"aiseed_proxy_routed_total", SourceGateway, Counter, "requests", []string{"deployment", "instance", "node"}, "Requests the gateway routed to each replica."},
	{"aiseed_proxy_retries_total", SourceGateway, Counter, "requests", []string{"deployment", "reason", "node"}, "Requests the gateway retried on another replica, by why."},
	{"aiseed_proxy_pd_fallback_total", SourceGateway, Counter, "requests", []string{"deployment", "reason", "node"}, "Prefill/decode requests the gateway served without disaggregation after the prefill step failed."},
	{"aiseed_proxy_pd_prefill_duration_ms_sum", SourceGateway, Counter, "milliseconds", []string{"deployment", "node"}, "Total time spent in the prefill step of prefill/decode requests; with _count, the mean."},
	{"aiseed_proxy_pd_prefill_duration_ms_count", SourceGateway, Counter, "requests", []string{"deployment", "node"}, "Prefill/decode requests whose prefill step was timed."},
	{"aiseed_proxy_accounting_dropped_total", SourceGateway, Counter, "events", []string{"node"}, "Usage accounting records the gateway dropped because its queue was full."},
	{"aiseed_proxy_routing_loaded", SourceGateway, Gauge, "boolean", []string{"node"}, "Whether the gateway's routing snapshot is loaded and /v1 routing is possible."},
	{"aiseed_proxy_route_deployments", SourceGateway, Gauge, "deployments", []string{"node"}, "Deployments in the gateway's current routing snapshot."},
	{"aiseed_proxy_route_targets", SourceGateway, Gauge, "targets", []string{"node"}, "Instance targets across the gateway's current routing snapshot."},
	{"aiseed_proxy_inflight_requests", SourceGateway, Gauge, "requests", []string{"node"}, "Requests the gateway is forwarding now, across all deployments."},
	{"aiseed_proxy_wake_held_requests", SourceGateway, Gauge, "requests", []string{"node"}, "Requests held while a sleeping deployment wakes."},
	{"aiseed_proxy_wake_held_limit", SourceGateway, Gauge, "requests", []string{"node"}, "Maximum requests the gateway holds while sleeping deployments wake."},
	{"aiseed_proxy_body_spooled_total", SourceGateway, Counter, "requests", []string{"node", "reason"}, "Request bodies moved from memory to a temporary file, by reason."},
	{"aiseed_proxy_body_spooled_bytes_total", SourceGateway, Counter, "bytes", []string{"node", "reason"}, "Bytes of request body data moved from memory to a temporary file, by reason."},
	{"aiseed_proxy_body_spool_errors_total", SourceGateway, Counter, "errors", []string{"node"}, "Request body spool attempts that failed, for example from a full disk."},
	{"aiseed_proxy_body_memory_bytes", SourceGateway, Gauge, "bytes", []string{"node"}, "Bytes of request body data currently buffered in memory."},
	{"aiseed_proxy_body_memory_budget_bytes", SourceGateway, Gauge, "bytes", []string{"node"}, "Maximum bytes of request body data the gateway buffers in memory."},
}

var bySeries = func() map[string]Definition {
	index := make(map[string]Definition, len(definitions))
	for _, d := range definitions {
		index[d.Series] = d
	}
	return index
}()

// Definitions returns the vocabulary sorted by series name.
func Definitions() []Definition {
	out := append([]Definition(nil), definitions...)
	sort.Slice(out, func(i, j int) bool { return out[i].Series < out[j].Series })
	return out
}

// Lookup reports the definition of a stored series.
func Lookup(series string) (Definition, bool) {
	d, ok := bySeries[series]
	return d, ok
}
