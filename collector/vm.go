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
	vmLabels = []string{"vm_id", "vm"}

	vmInfoDesc            = newDesc("vm", "info", "Virtual machine information.", "vm_id", "vm", "host_id")
	vmPoweredOnDesc       = newDesc("vm", "powered_on", "Whether the virtual machine is powered on.", vmLabels...)
	vmCPUsDesc            = newDesc("vm", "cpus", "Number of virtual CPUs.", vmLabels...)
	vmMemoryDesc          = newDesc("vm", "memory_capacity_bytes", "Configured memory.", vmLabels...)
	vmDatastoreUsedDesc   = newDesc("vm", "datastore_used_bytes", "Datastore space committed to the virtual machine.", "vm_id", "vm", "datastore_id")
	vmSnapshotCreatedDesc = newDesc("vm", "snapshot_created_timestamp_seconds", "Creation time of a snapshot.", "vm_id", "vm", "snapshot_id", "snapshot")

	vmQueries = []perfQuery{
		newPerfQuery("vm", vmLabels, "", computeCounters),
		newPerfQuery("vm", vmLabels, "interface", vmNetworkCounters),
		newPerfQuery("vm", vmLabels, "datastore_uuid", datastoreIOCounters),
	}
)

// collectVMs emits inventory for every virtual machine, and performance for powered on ones.
func collectVMs(ctx context.Context, s *vsphere.Session, module *config.Module, ch chan<- prometheus.Metric) error {
	var vms []mo.VirtualMachine
	if err := s.Retrieve(ctx, "VirtualMachine", []string{"summary", "runtime", "storage", "snapshot"}, &vms); err != nil {
		return err
	}

	var refs []types.ManagedObjectReference
	labels := make(map[types.ManagedObjectReference][]string)
	for _, vm := range vms {
		id, name := vm.Self.Value, vm.Summary.Config.Name
		poweredOn := vm.Runtime.PowerState == types.VirtualMachinePowerStatePoweredOn

		// Inaccessible virtual machines may have no host, storage or configuration.
		var hostID string
		if vm.Runtime.Host != nil {
			hostID = vm.Runtime.Host.Value
		}
		gauge(ch, vmInfoDesc, 1, id, name, hostID)
		gauge(ch, vmPoweredOnDesc, boolValue(poweredOn), id, name)
		if cpus := vm.Summary.Config.NumCpu; cpus > 0 {
			gauge(ch, vmCPUsDesc, float64(cpus), id, name)
		}
		if memory := vm.Summary.Config.MemorySizeMB; memory > 0 {
			gauge(ch, vmMemoryDesc, float64(memory)*1024*1024, id, name)
		}
		if vm.Storage != nil {
			for _, usage := range vm.Storage.PerDatastoreUsage {
				gauge(ch, vmDatastoreUsedDesc, float64(usage.Committed), id, name, usage.Datastore.Value)
			}
		}
		if vm.Snapshot != nil {
			collectSnapshots(ch, id, name, vm.Snapshot.RootSnapshotList)
		}

		if poweredOn {
			refs = append(refs, vm.Self)
			labels[vm.Self] = []string{id, name}
		}
	}

	var errs []error
	for _, query := range vmQueries {
		errs = append(errs, query.collect(ctx, s, module, ch, refs, labels))
	}
	return errors.Join(errs...)
}

func collectSnapshots(ch chan<- prometheus.Metric, vmID, vmName string, snapshots []types.VirtualMachineSnapshotTree) {
	for _, snapshot := range snapshots {
		gauge(ch, vmSnapshotCreatedDesc, float64(snapshot.CreateTime.Unix()), vmID, vmName, snapshot.Snapshot.Value, snapshot.Name)
		collectSnapshots(ch, vmID, vmName, snapshot.ChildSnapshotList)
	}
}
