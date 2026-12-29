# vmware-exporter

A [Prometheus](https://prometheus.io) exporter for VMware vCenter, following the
[multi-target exporter pattern](https://prometheus.io/docs/guides/multi-target-exporter/).

This is a hard fork of [prezhdarov/vmware-exporter](https://github.com/prezhdarov/vmware-exporter); 
It is not compatible with the original: see the [changelog](CHANGELOG.md) before upgrading.

I'm grateful to prezhdarov for all the initial work.

## Endpoints

| path | description |
| ---- | ----------- |
| `/probe?target=<vcenter>[&module=<name>]` | Logs in to the vCenter and returns its metrics |
| `/metrics` | Metrics about the exporter itself, never about a vCenter |
| `/-/healthy` | Liveness check |

## Quick start

Copy [vmware.example.yml](vmware.example.yml) to `vmware.yml`, edit it, then run either:

```sh
go install github.com/britcey/vmware-exporter@latest
vmware-exporter --config.file=vmware.yml
```

or the container, mounting a directory that holds `vmware.yml` and any password files:

```sh
docker run -p 9169:9169 -v "$PWD/config:/etc/vmware-exporter:ro" ghcr.io/britcey/vmware-exporter:latest
```

The container runs as UID 65534, which must be able to read the mounted files.

```sh
curl 'http://localhost:9169/probe?target=vcenter.example.com'
```

A read-only vCenter role is enough.

## Configuration

The configuration file defines *modules*, each with its own credentials and settings.
`/probe` uses the module named `default` unless the `module` parameter says otherwise.

| key | default | description |
| --- | ------- | ----------- |
| `username` | required | vCenter user |
| `password` / `password_file` | one is required | Password, or a file containing it |
| `targets` | any | Allowed values of the `target` parameter, as `host` or `host:port` |
| `scheme` | `https` | `https` or `http` |
| `tls_config` | | [TLS settings](https://prometheus.io/docs/prometheus/latest/configuration/configuration/#tls_config), such as `ca_file` or `insecure_skip_verify` |
| `timeout` | `30s` | Upper limit for a probe |
| `sample_window` | `20s` | Performance values are averaged over this window; a multiple of `20s`. Set it to your scrape interval |
| `collectors` | all | Any of `cluster`, `datacenter`, `datastore`, `host`, `vm` |

### TLS certificates

vCenter certificates are verified by default. To ignore certificate errors, such as for a
self-signed or expired certificate, set this in the module:

```yaml
modules:
  default:
    username: prometheus@vsphere.local
    password_file: vcenter-password
    tls_config:
      insecure_skip_verify: true
```

To keep verification with a private CA, use `ca_file: vcenter-ca.pem` instead. A vCenter that
only offers TLS older than 1.2 also needs `min_version: TLS10`.

### Securing /probe

`/probe` logs in to whatever `target` it is given using the module's credentials. Without
`targets`, anyone who can reach the exporter can point it at their own host and receive them.
The default listen address is every interface, so either listen on loopback only:

```sh
vmware-exporter --config.file=vmware.yml --web.listen-address=127.0.0.1:9169
```

(for the container, publish with `-p 127.0.0.1:9169:9169`), require authentication with
`--web.config.file`, or list the `targets`. A listed module answers other targets with
HTTP 403; the parameter must match an entry exactly, including any port.

### Command line flags

| flag | default | description |
| ---- | ------- | ----------- |
| `--config.file` | `vmware.yml` | Configuration file |
| `--config.check` | | Validate the configuration and exit |
| `--web.listen-address` | `:9169` | Address to listen on, repeatable |
| `--web.config.file` | | [TLS and basic authentication](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md) for the exporter |
| `--web.systemd-socket` | | Use systemd socket activation |
| `--web.telemetry-path` | `/metrics` | Path of the exporter's own metrics |
| `--probe.max-concurrent` | `20` | Further probes get HTTP 503; `0` disables the limit |
| `--probe.timeout-offset` | `500ms` | Subtracted from the Prometheus scrape timeout |
| `--log.level` | `info` | `debug`, `info`, `warn` or `error` |
| `--log.format` | `logfmt` | `logfmt` or `json` |
| `--version` | | Print the version |

The configuration is read at startup. Password files are re-read on every probe.

## Prometheus configuration

```yaml
scrape_configs:
  - job_name: vmware
    metrics_path: /probe
    scrape_interval: 1m
    scrape_timeout: 50s
    params:
      module: [default]
    static_configs:
      - targets: [vcenter.example.com]
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: vmware-exporter:9169

  - job_name: vmware-exporter
    static_configs:
      - targets: [vmware-exporter:9169]
```

Metrics carry no label naming the vCenter; the `instance` label set by the relabelling
above does that. The [dashboards](dashboards/) rely on it.

### Dashboards for migrations

The [compatibility dashboards](dashboards/compatibility/) query metrics from both
this exporter and prezhdarov/vmware-exporter directly, converting legacy units
and labels at query time. Import the five JSON files into Grafana; no recording
rules or backfill are required. The dashboards have separate titles and UIDs, so
they can coexist with the originals.

The queries assume legacy series have their original `vcenter` label and current
series do not. For continuous graphs across an upgrade, the old `vcenter`
value and the new `instance` value must match; retain the same other scrape
labels, including `job`. Prometheus must still retain the legacy series.
When both schemas produce the same label set at a given time, the current
metric takes precedence. Concurrent scrapes with different labels are separate
series, not deduplicated.

Dashboard variables search the selected time range, so historical-only entities
can be selected. Long ranges may make these queries expensive. The queries assume
the legacy exporter's default 20-second `vmware.granularity`; its summation
conversions need adjustment in the dashboard queries for another sampling interval.
Legacy inventory only includes powered-on VMs, so their presence is used as the
legacy powered-on signal.
The old exporter did not resolve nested inventory folders: affected clusters
and datastores may lack a datacenter association in the compatibility dashboards.

## Metrics

Values use base units: bytes, seconds, hertz, and ratios from 0 to 1.

### Probe status

A probe that cannot reach or log in to its vCenter is still HTTP 200. Alert on
`vmware_probe_success == 0`, which also covers a failing collector.

`vmware_probe_success`, `vmware_probe_duration_seconds`,
`vmware_scrape_collector_success{collector}`, `vmware_scrape_collector_duration_seconds{collector}`

### Inventory

| metric | labels besides the value |
| ------ | ------ |
| `vmware_vcenter_info` | `version`, `build`, `patch` |
| `vmware_datacenter_info` | `datacenter_id`, `datacenter` |
| `vmware_cluster_info` | `compute_id`, `cluster`, `datacenter_id` |
| `vmware_compute_info` (standalone hosts) | `compute_id`, `compute`, `datacenter_id` |
| `vmware_compute_datastore_info` | `compute_id`, `datastore_id` |
| `vmware_datastore_info` | `datastore_id`, `datastore`, `type`, `datastore_uuid`, `datacenter_id` |
| `vmware_host_info` | `host_id`, `host`, `compute_id` |
| `vmware_host_hardware_info` | `host_id`, `host`, `vendor`, `model`, `cpu_type` |
| `vmware_host_software_info` | `host_id`, `host`, `software`, `version`, `build` |
| `vmware_vm_info` | `vm_id`, `vm`, `host_id` |

### Datastores

Labelled `datastore_id`, `datastore`: `vmware_datastore_capacity_bytes`, `_free_bytes`,
`_provisioned_bytes`, `_accessible`.

### Hosts

Labelled `host_id`, `host`:

- State, for every host: `vmware_host_powered_on`, `_connected`, `_maintenance_mode`
- Capacity, for connected and powered on hosts: `vmware_host_cpu_cores`, `_cpu_threads`,
  `_cpu_frequency_hertz`, `_memory_capacity_bytes`

### Virtual machines

Labelled `vm_id`, `vm`, for every VM: `vmware_vm_powered_on`, `_cpus`, `_memory_capacity_bytes`,
`_datastore_used_bytes{datastore_id}`, `_snapshot_created_timestamp_seconds{snapshot_id, snapshot}`

### Performance

From the realtime statistics of connected and powered on hosts and of powered on VMs,
prefixed `vmware_host_` or `vmware_vm_`. Which of them exist depends on the vCenter.

- CPU: `cpu_usage_hertz`, `cpu_demand_hertz`, `cpu_entitlement_hertz`, `cpu_latency_ratio`,
  `cpu_readiness_ratio`, `cpu_ready_ratio`, `cpu_costop_ratio`, `cpu_maxlimited_ratio`
  (the last three are summed over CPUs, so divide by the CPU count)
- Memory: `memory_entitlement_bytes`, `memory_active_bytes`, `memory_shared_bytes`,
  `memory_ballooned_bytes`, `memory_swapped_bytes`, `memory_consumed_bytes`
- `uptime_seconds`
- Per NIC (`interface`): `network_receive_bytes_per_second`, `network_transmit_bytes_per_second`,
  and for hosts `network_{receive,transmit}_{errors,drops}_per_second`
- Per datastore (`datastore_uuid`): `datastore_{read,write}_bytes_per_second`,
  `datastore_{read,write}_ops_per_second`, `datastore_{read,write}_latency_seconds`

To name the datastore, join on its UUID:

```promql
vmware_vm_datastore_read_latency_seconds
  * on (instance, datastore_uuid) group_left (datastore) vmware_datastore_info
```

## Development

```sh
make             # list all targets
make all         # lint, test and build into bin/
make run ARGS=--log.level=debug
make docker
```

`go test ./dashboards` also checks the compatibility queries with `promtool`
when it is available.

`make lint` installs the pinned golangci-lint into `bin/` on first use.

`make build` stamps the version, short revision, branch, build user and date into the binary.
Override them with `REVISION`, `BRANCH`, `BUILD_USER` and `BUILD_DATE`.

To release, update [VERSION](VERSION) and the changelog, merge, then push a matching tag
such as `v1.0.0`. The release workflow publishes the container image.

## License

[Apache License 2.0](LICENSE)
