package collector

import (
	"context"
	"errors"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

var (
	hostLabels = []string{"host_id", "host"}

	hostPoweredOnDesc    = newDesc("host", "powered_on", "Whether the host is powered on.", hostLabels...)
	hostConnectedDesc    = newDesc("host", "connected", "Whether the host is connected.", hostLabels...)
	hostMaintenanceDesc  = newDesc("host", "maintenance_mode", "Whether the host is in maintenance mode.", hostLabels...)
	hostInfoDesc         = newDesc("host", "info", "Host information.", "host_id", "host", "compute_id")
	hostHardwareInfoDesc = newDesc("host", "hardware_info", "Host hardware information.", "host_id", "host", "vendor", "model", "cpu_type")
	hostSoftwareInfoDesc = newDesc("host", "software_info", "Host software information.", "host_id", "host", "software", "version", "build")
	hostCoresDesc        = newDesc("host", "cpu_cores", "Number of physical CPU cores.", hostLabels...)
	hostThreadsDesc      = newDesc("host", "cpu_threads", "Number of logical CPU threads.", hostLabels...)
	hostFrequencyDesc    = newDesc("host", "cpu_frequency_hertz", "Frequency of one CPU core.", hostLabels...)
	hostMemoryDesc       = newDesc("host", "memory_capacity_bytes", "Installed memory.", hostLabels...)

	hostQueries = []perfQuery{
		newPerfQuery("host", hostLabels, "", computeCounters),
		newPerfQuery("host", hostLabels, "interface", hostNetworkCounters),
		newPerfQuery("host", hostLabels, "datastore_uuid", datastoreIOCounters),
	}
)

// collectHosts emits information about every host, but capacity and performance
// only for hosts that are powered on and connected.
func collectHosts(ctx context.Context, s *vsphere.Session, module *config.Module, ch chan<- prometheus.Metric) error {
	var hosts []mo.HostSystem
	if err := s.Retrieve(ctx, "HostSystem", []string{"parent", "summary", "runtime"}, &hosts); err != nil {
		return err
	}

	var refs []types.ManagedObjectReference
	labels := make(map[types.ManagedObjectReference][]string)
	for _, host := range hosts {
		id, name := host.Self.Value, host.Summary.Config.Name
		poweredOn := host.Runtime.PowerState == types.HostSystemPowerStatePoweredOn
		connected := host.Runtime.ConnectionState == types.HostSystemConnectionStateConnected

		gauge(ch, hostPoweredOnDesc, boolValue(poweredOn), id, name)
		gauge(ch, hostConnectedDesc, boolValue(connected), id, name)
		gauge(ch, hostMaintenanceDesc, boolValue(host.Runtime.InMaintenanceMode), id, name)

		var computeID string
		if host.Parent != nil {
			computeID = host.Parent.Value
		}
		gauge(ch, hostInfoDesc, 1, id, name, computeID)

		if product := host.Summary.Config.Product; product != nil {
			gauge(ch, hostSoftwareInfoDesc, 1, id, name, product.Name, product.Version, product.Build)
		}
		hardware := host.Summary.Hardware
		if hardware != nil {
			gauge(ch, hostHardwareInfoDesc, 1, id, name, hardware.Vendor, hardware.Model, hardware.CpuModel)
		}

		if !poweredOn || !connected {
			continue
		}
		refs = append(refs, host.Self)
		labels[host.Self] = []string{id, name}
		if hardware != nil {
			gauge(ch, hostCoresDesc, float64(hardware.NumCpuCores), id, name)
			gauge(ch, hostThreadsDesc, float64(hardware.NumCpuThreads), id, name)
			gauge(ch, hostFrequencyDesc, float64(hardware.CpuMhz)*1e6, id, name)
			gauge(ch, hostMemoryDesc, float64(hardware.MemorySize), id, name)
		}
	}

	var errs []error
	for _, query := range hostQueries {
		errs = append(errs, query.collect(ctx, s, module, ch, refs, labels))
	}
	return errors.Join(errs...)
}
