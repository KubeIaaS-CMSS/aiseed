# Additional accelerator CLI captures

These files are imported without changing their captured content from gpuworks
commit `32d54b3e1bb672eb2c170d568501008d38555489` on 2026-12-14.
Original source tree: <https://github.com/flitai-io/gpuworks/tree/32d54b3e1bb672eb2c170d568501008d38555489/internal/agent/gpu/testdata>.
This import does not represent an aiseed hardware test.

- Iluvatar: `iluvatar-*`, sixteen MR-V100 cards, Linux amd64,
  ixsmi/driver 5.0.0, captured on `ilu-mr-v100-host`, 2026-12-07.
  Exact commands and scope are retained in `iluvatar-fixtures.md`.
- Moore Threads: `mthreads-s4000-8cards.json`, the raw
  `mthreads-gmi -q --json` answer from eight MTT S4000 cards on 2026-12-02.
  The source driver identifies the measured host driver as 5.2.0-server
  and native architecture as mp_22. The CLI's own driver-version value is
  preserved in the JSON; it is not replaced with a later version.
- MetaX: `mx-smi-{list,metrics,process,process-empty,summary,version}.*`,
  eight MXC550 cards, mx-smi 3.100.0, captured 2026-11-20.
  The upstream captures replace UUIDs and serial numbers while retaining
  timestamps and process names. Commands are `mx-smi -L`, `-s`,
  `--show-version`, `--show-process`, and
  `-o <file> --show-memory --show-usage --show-temperature`.

The upstream definitions claim Iluvatar Docker and Moore Threads Docker,
nerdctl, runveil, sleep/wake, PD and PP. These comments and CLI captures do
not supply per-combination machines, image digests and executed acceptance
commands. No qualifying report was found in the available fixed snapshot;
bounded retrieval of the MUSA README and support-matrix documentation failed
with a GitHub connection error. These workload capabilities are therefore
withheld in aiseed: all three vendors have empty runtime lists and no workload
features. This is a narrower scope than the upstream definitions.

No inference image or release tag is added by this import. Local fixture
checks prove parsing, identity guards, private device-mapping preparation and
error handling. The public injection entry points reject workloads through
the declared runtime policy. Non-zero/non-contiguous hardware selection,
ungranted-device isolation, engine start and chat were not executed on
hardware for this change. Reopening any runtime or feature requires the
per-combination machine, driver/user-space versions, image digest, executed
commands and results described in ADR 0102.
