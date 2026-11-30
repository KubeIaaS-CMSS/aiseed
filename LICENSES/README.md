# Third-party license texts

These are the verbatim license texts referenced by the root `NOTICE` file.
`package_release.sh` copies this directory into every release archive so the
licenses travel with the binaries.

| File | Component | Source |
|---|---|---|
| `Apache-2.0.txt` | Apache-2.0 licensed components | SPDX license-list-data `text/Apache-2.0.txt` |
| `GPL-2.0.txt` | PRoot | GNU `old-licenses/gpl-2.0.txt` |
| `GPL-3.0.txt` | talloc (GPL-3.0 option) | SPDX `text/GPL-3.0-only.txt` |
| `LGPL-3.0.txt` | talloc | SPDX `text/LGPL-3.0-only.txt` |
| `MulanPSL-2.0.txt` | ubs-virt | SPDX `text/MulanPSL-2.0.txt` |
| `HAMi-core-NOTICE.txt` | HAMi-core (`libvgpu.so`) | `Project-HAMi/HAMi-core` `NOTICE` |
| `perftest-COPYING.txt` | perftest | `linux-rdma/perftest` `COPYING` @ tag `26.07.8` |
| `rdma-core/` | rdma-core (bundled with perftest) | `linux-rdma/rdma-core` `COPYING*` @ tag `v35.0` |

The perftest and rdma-core versions above match `build/runtime-assets/manifest.json`.
When bumping a pinned upstream version, refresh the matching text here.
