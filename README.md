
# vmware-exporter

[![Go Report Card](https://goreportcard.com/badge/github.com/prezhdarov/vmware-exporter)](https://goreportcard.com/report/github.com/prezhdarov/vmware-exporter)

This is a simple prometheus exporter that collects various metrics from a vCenter. 


## How to use

Run the exporter in a docker container (or start as a process) with all the settings necessary. Scrape it..

Exporter scrapes a single vCenter host when /metrics path is used. Multiple vCenter hosts can be scraped using /probe, with optional named modules for different credentials and VMware settings.

### Settings 

The exporter can be configured via command line options, environment variables, a yaml config file or a combination of all three. The environment variables set will be overwritten by the contents of the config file, which then will be overwritten by any command line option set at startup. 
The options available are:

| key | description |
| --- | ----------- |
| -envflag.enable | Tells the exporter to use enviromnent flags in its configuration |
| -envflag.prefix | This allows to prefix the environment variables that will be used for configuration | 
| -file | Path to a yaml configuration file that follows the structure of command line options |
| -http.address | The address and port the exporter will bind to in host:port format (default: ":9169") |
| -log.format | Can be either json or logfmt (default: logfmt) |
| -log.level | One of debug,info,warn or error (default: debug) - Don't expect much..|
| -prom.maxRequests | Max concurrent scrape requests across /metrics and /probe, further requests get HTTP 503 (default: 20, 0 disables) |
| -web.config.file | Path to a [web configuration file](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md) that enables TLS or basic authentication |
| -disable.exporter.metrics | Disables exporter process metrics |
| -disable.exporter.target | Disables exporter default target - /metrics will only return exporter data - use /probe |
| -disable.default.collectors | Disables all collectors enabled by default |
| -collector.datacenter | Enables or disables DataCenter metrics collection (default: enabled) |
| -collector.cluster | Enables or disables Cluster metrics collection (default: enabled) |
| -collector.datastore | Enables or disables Datastore metrics collection (default: enabled) |
| -collector.host | Enables or disables Host metrics collection (default: enabled) |
| -collector.vm | Enables or disables Virtual Machine metrics collection (default: enabled) |
| -collector.esxcli.host.nic | Collects ESXi NIC firmware information using esxcli invoked through the vCenter (default: disabled) |
| -collector.esxcli.storage | Collects ESXi storage firmware information using esxcli invoked through the vCenter (default: disabled) |
| -vmware.allowedTargets | Comma-separated targets that /probe may connect to. Empty allows any target, see [Securing /probe](#securing-probe) |
| -vmware.granularity | vCenter performance sampling interval in seconds. Realtime host and VM statistics use 20 (default 20) |
| -vmware.insecureTLS | Trust insecure vCenter TLS (true) or verify (default) |
| -vmware.interval | How often data will be collected, in seconds. Scrapes time out 2s sooner (default 20) |
| -vmware.password | Password for the user above |
| -vmware.schema | Use HTTP or HTTPS (default "https") |
| -vmware.username | Username to login to vCenter server |
| -vmware.vcenter | vCenter server address in host:port format. This is not the vCenter Management Console |

### Modules

The existing flat YAML configuration remains supported. Add `modules` to define per-environment VMware settings:

```yaml
vmware.username: shared-user
vmware.insecureTLS: false
modules:
  dev:
    vmware.username: dev-user
    vmware.password: dev-password
    vmware.insecureTLS: true
  prod:
    vmware.username: prod-user
    vmware.password: prod-password
```

Keep configuration files containing passwords appropriately protected. Modules can override `vmware.username`, `vmware.password`, `vmware.vcenter`, `vmware.schema`, `vmware.insecureTLS`, `vmware.interval`, `vmware.granularity`, and `vmware.allowedTargets`. Other settings, including collector selection, remain global. Each module inherits the effective global VMware settings (environment, then flat file, then command-line flags), and explicitly specified module values take precedence. A key with no value (`vmware.password:`) is an error: remove it to inherit the global value, or use `""` to clear it. The interval must exceed 2 seconds and granularity must be positive, both globally and in every module.

`/probe?target=vcenter.example.com&module=dev` uses the `dev` settings. The required `target` parameter overrides the module's `vmware.vcenter`. If `module` is omitted, `default` is used; an unknown module returns HTTP 400. An optional `default` module can override global VMware settings for both `/metrics` and default `/probe` scrapes. Without one, the global settings are the default.

For example, configure Prometheus to pass a module and route target addresses to the exporter:

```yaml
scrape_configs:
  - job_name: vmware-dev
    metrics_path: /probe
    params:
      module: [dev]
    static_configs:
      - targets: [vcenter-dev.example.com]
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: vmware-exporter:9169
```

### Securing /probe

`/probe` logs in to whatever `target` it is given using the selected module's credentials. Without restrictions, anyone who can reach the exporter can point it at their own host and receive those credentials. List the permitted targets globally or per module:

```yaml
modules:
  prod:
    vmware.username: prod-user
    vmware.password: prod-password
    vmware.allowedTargets: "vcenter1.example.com,vcenter2.example.com:443"
```

Each entry must match the `target` parameter exactly, including any port. Other targets get HTTP 403. The exporter logs a warning at startup for each module that has a username but no allowed targets. Use `-web.config.file` to require TLS or basic authentication as well.

### Metric notes

`vmware_vm_snapshot_info` has one series per snapshot, including child snapshots and snapshots of powered-off VMs. The `snapshotmo` label tells them apart.

The esxcli collectors are a very specific use case that probably is not going to be needed by anyone. Left the code in here as an example on how custom information can be collected using esxcli command tool remotely via vCenter SOAP API 