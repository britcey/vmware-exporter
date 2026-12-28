# Changelog

## 1.0.0

First release of the hard fork of [prezhdarov/vmware-exporter](https://github.com/prezhdarov/vmware-exporter),
branched after its v0.1.18. Nothing is backwards compatible.

### Changed

- The module path is now `github.com/britcey/vmware-exporter`.
- `github.com/prezhdarov/prometheus-exporter` is replaced by the Prometheus `client_golang`,
  `common` and `exporter-toolkit` libraries.
- `/metrics` only returns metrics about the exporter. vCenters are only scraped through `/probe`.
- A failed probe returns HTTP 200 with `vmware_probe_success 0` instead of HTTP 500.
- Flags follow Prometheus conventions (`--web.listen-address`, `--config.file`, ...).
  Environment variables and flags for vCenter settings are gone; everything is in the modules of
  the configuration file.
- The `target` parameter of `/probe` must be a plain `host` or `host:port`.
- The Prometheus scrape timeout limits the probe.
- Metrics use base units and Prometheus naming, and no longer have a `vcenter` label.
  Use the `instance` label.
- The container runs as an unprivileged user and is published to `ghcr.io/britcey/vmware-exporter`.
- The default log level is `info`.

### Removed

- The esxcli collectors.
- `vmware.granularity`: realtime statistics are always sampled every 20 seconds.

### Fixed

- Clusters and datastores in nested folders are assigned to their datacenter.
- Standalone hosts are reported when the vCenter also has clusters.
- Info metrics cover powered off VMs and disconnected hosts.
- Missing samples (`-1`) no longer distort performance averages, which are no longer truncated.
- Network error and drop panels no longer multiply counts by 8192.
- Dashboards: a latency panel used the non-PromQL `topk_avg`, per-host CPU overcommit
  returned nothing, and cluster network legends did not name the interface.
- Connecting to an unresponsive vCenter is bound by the probe timeout.
- Builds report their version, revision, branch, build user and date.

### Migrating

Configuration:

| old | new |
| --- | --- |
| `vmware.username`, `vmware.password` | `username`, `password` or `password_file` |
| `vmware.allowedTargets: "a,b"` | `targets: [a, b]` |
| `vmware.vcenter` | the `target` parameter of `/probe` |
| `vmware.schema` | `scheme` |
| `vmware.insecureTLS` | `tls_config.insecure_skip_verify` |
| `vmware.interval` | `sample_window` and `timeout` |
| `collector.*` flags | `collectors` in a module |
| `-http.address` | `--web.listen-address` |
| `-prom.maxRequests` | `--probe.max-concurrent` |

Labels:

| old | new |
| --- | --- |
| `vcenter` | `instance` |
| `hostmo`, `vmmo`, `dsmo`, `dcmo` | `host_id`, `vm_id`, `datastore_id`, `datacenter_id` |
| `cmo` | `compute_id` |
| `vmwcluster`, `ds`, `dc` | `cluster`, `datastore`, `datacenter` |
| `pfinstance` | `interface` (network), `datastore_uuid` (datastore) |
| `foldermo` | `datacenter_id` |

Metrics, all prefixed `vmware_`. `*` stands for both `host` and `vm`.

| old | new |
| --- | --- |
| `host_cpu_corecount`, `host_cpu_threadcount` | `host_cpu_cores`, `host_cpu_threads` |
| `host_cpu_capacity` (MHz) | `host_cpu_frequency_hertz` |
| `host_mem_capacity` | `host_memory_capacity_bytes` |
| `vm_cpu_corecount` | `vm_cpus` |
| `vm_mem_capacity` (MiB) | `vm_memory_capacity_bytes` |
| `vm_datastore_capacity_used` | `vm_datastore_used_bytes` |
| `vm_snapshot_info` | `vm_snapshot_created_timestamp_seconds` |
| `datastore_capacity`, `datastore_free` | `datastore_capacity_bytes`, `datastore_free_bytes` |
| `datastore_disk_provisioned_latest` (KiB) | `datastore_provisioned_bytes` |
| `datastore_disk_used_latest` | `datastore_capacity_bytes - datastore_free_bytes` |
| `folder_info` | removed, use `datacenter_id` |
| `cluster_datastores`, `compute_datastores` | `compute_datastore_info`, one series per datastore |
| `*_cpu_usagemhz_average`, `*_cpu_demand_average`, `*_cpu_entitlement_latest` (MHz) | `*_cpu_usage_hertz`, `*_cpu_demand_hertz`, `*_cpu_entitlement_hertz` |
| `*_cpu_latency_average`, `*_cpu_readiness_average` (percent x 100) | `*_cpu_latency_ratio`, `*_cpu_readiness_ratio` |
| `*_cpu_ready_summation`, `*_cpu_costop_summation`, `*_cpu_maxlimited_summation` (ms per 20s) | `*_cpu_ready_ratio`, `*_cpu_costop_ratio`, `*_cpu_maxlimited_ratio` |
| `*_mem_{entitlement,active,shared,swapped,consumed}_average` (KiB) | `*_memory_{entitlement,active,shared,swapped,consumed}_bytes` |
| `*_mem_vmmemctl_average` (KiB) | `*_memory_ballooned_bytes` |
| `*_sys_uptime_latest` | `*_uptime_seconds` |
| `*_net_bytesRx_average`, `*_net_bytesTx_average` (KiB/s) | `*_network_receive_bytes_per_second`, `*_network_transmit_bytes_per_second` |
| `host_net_{errors,dropped}{Rx,Tx}_summation` | `host_network_{receive,transmit}_{errors,drops}_per_second` |
| `*_datastore_read_average`, `*_datastore_write_average` (KiB/s) | `*_datastore_read_bytes_per_second`, `*_datastore_write_bytes_per_second` |
| `*_datastore_number{Read,Write}Averaged_average` | `*_datastore_{read,write}_ops_per_second` |
| `*_datastore_total{Read,Write}Latency_average` (ms) | `*_datastore_{read,write}_latency_seconds` |
