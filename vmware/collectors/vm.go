package vmwareCollectors

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prezhdarov/prometheus-exporter/pkg/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/performance"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

const (
	vmSubsystem = "vm"
)

var vmCollectorFlag = flag.Bool(fmt.Sprintf("collector.%s", vmSubsystem), collector.DefaultEnabled, fmt.Sprintf("Enable the %s collector (default: %v)", vmSubsystem, collector.DefaultEnabled))
var (
	cVMCounters = []string{"cpu.usagemhz.average", "cpu.demand.average", "cpu.latency.average", "cpu.entitlement.latest",
		"cpu.ready.summation", "cpu.readiness.average", "cpu.costop.summation", "cpu.maxlimited.summation",
		"mem.entitlement.average", "mem.active.average", "mem.shared.average", "mem.vmmemctl.average",
		"mem.swapped.average", "mem.consumed.average", "sys.uptime.latest",
	} //Common or generic counters that need not be instanced
	iVMCounters = []string{"net.bytesRx.average", "net.bytesTx.average",
		"datastore.read.average", "datastore.write.average", "datastore.numberReadAveraged.average",
		"datastore.numberWriteAveraged.average", "datastore.totalReadLatency.average", "datastore.totalWriteLatency.average"} //Counters that come in multiple i
)

type vmCollector struct {
	logger *slog.Logger
}

func init() {
	collector.RegisterCollector(vmSubsystem, vmCollectorFlag, NewvmCollector)
}

// NewMeminfoCollector returns a new Collector exposing memory stats.
func NewvmCollector(logger *slog.Logger) (collector.Collector, error) {
	return &vmCollector{logger}, nil
}

func hostMOFromRuntime(runtime types.VirtualMachineRuntimeInfo) string {
	if runtime.Host == nil {
		return ""
	}

	return runtime.Host.Value
}

func (c *vmCollector) Update(ch chan<- prometheus.Metric, namespace string, clientAPI collector.ClientAPI, loginData map[string]interface{}, params map[string]string) error {

	var (
		vms     []mo.VirtualMachine
		vmRefs  []types.ManagedObjectReference
		vmNames = make(map[string]string)
	)

	begin := time.Now()

	err := fetchProperties(
		loginData["ctx"].(context.Context), loginData["view"].(*view.Manager), loginData["client"].(*vim25.Client),
		[]string{"VirtualMachine"}, []string{"summary", "runtime", "storage", "snapshot", "snapshot.rootSnapshotList", "snapshot.currentSnapshot"}, &vms, c.logger,
	)
	if err != nil {
		return err

	}

	wg := sync.WaitGroup{}

	for _, vm := range vms {
		hostMO := hostMOFromRuntime(vm.Runtime)

		vmLabels := map[string]string{
			"vmmo":    vm.Self.Value,
			"vm":      vm.Summary.Config.Name,
			"hostmo":  hostMO,
			"vcenter": loginData["target"].(string),
		}

		vmPoweredOn := vm.Runtime.PowerState == "poweredOn"

		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc(
				prometheus.BuildFQName(namespace, vmSubsystem, "powered_on"),
				"Whether the virtual machine is powered on", nil, vmLabels,
			), prometheus.GaugeValue,
			func(poweredOn bool) float64 {
				if poweredOn {
					return 1
				}
				return 0
			}(vmPoweredOn),
		)

		if vmPoweredOn {

			vmRefs = append(vmRefs, vm.Self)

			vmNames[vm.Self.Value] = vm.Summary.Config.Name

			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc(
					prometheus.BuildFQName(namespace, vmSubsystem, "info"),
					"This is basic vm info to be used for parent reference", nil,
					map[string]string{"vmmo": vm.Self.Value, "vm": vm.Summary.Config.Name, "hostmo": hostMO, "vcenter": loginData["target"].(string)},
				), prometheus.GaugeValue, 1.0,
			)

			//vmLabels := map[string]string{"vmmo": vm.Self.Value, "vm": vm.Summary.Config.Name, "vcenter": loginData["target"].(string)}

			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc(
					prometheus.BuildFQName(namespace, vmSubsystem, "cpu_corecount"),
					"Number of virtual CPUs", nil, map[string]string{"vmmo": vm.Self.Value, "vm": vm.Summary.Config.Name, "hostmo": hostMO, "vcenter": loginData["target"].(string)},
				), prometheus.GaugeValue, float64(vm.Summary.Config.NumCpu),
			)

			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc(
					prometheus.BuildFQName(namespace, vmSubsystem, "mem_capacity"),
					"Virtual memory configured in MB", nil, map[string]string{"vmmo": vm.Self.Value, "vm": vm.Summary.Config.Name, "hostmo": hostMO, "vcenter": loginData["target"].(string)},
				), prometheus.GaugeValue, float64(vm.Summary.Config.MemorySizeMB),
			)

			for _, datastore := range vm.Storage.PerDatastoreUsage {

				ch <- prometheus.MustNewConstMetric(
					prometheus.NewDesc(
						prometheus.BuildFQName(namespace, vmSubsystem, "datastore_capacity_used"),
						"Datastore space committed to the virtual machine in bytes", nil,
						map[string]string{"vmmo": vm.Self.Value, "vm": vm.Summary.Config.Name,
							"vcenter": loginData["target"].(string), "dsmo": datastore.Datastore.Value},
					), prometheus.GaugeValue, float64(datastore.Committed),
				)
			}
		}

		// Set the value of each snapshot metric to the unix timestamp of its creation.
		if vm.Snapshot != nil {
			c.logger.Debug("vm has snapshots", "vm", vm.Summary.Config.Name)
			emitSnapshots(ch, namespace, loginData["target"].(string), &vm, vm.Snapshot.RootSnapshotList)
		}

	}

	c.logger.Debug("time to process property collector for vm", "duration_seconds", time.Since(begin).Seconds())

	begin = time.Now()

	var instanceErr, commonErr error

	if len(vmRefs) > 0 {

		wg.Add(2)
		go func() {
			defer wg.Done()
			commonErr = scrapePerformance(loginData["ctx"].(context.Context), ch, c.logger, loginData["samples"].(int32), loginData["interval"].(int32), loginData["perf"].(*performance.Manager),
				loginData["target"].(string), "VirtualMachine", namespace, vmSubsystem, "", cVMCounters,
				loginData["counters"].(map[string]*types.PerfCounterInfo), vmRefs, vmNames)
		}()
		go func() {
			defer wg.Done()
			instanceErr = scrapePerformance(loginData["ctx"].(context.Context), ch, c.logger, loginData["samples"].(int32), loginData["interval"].(int32), loginData["perf"].(*performance.Manager),
				loginData["target"].(string), "VirtualMachine", namespace, vmSubsystem, "*", iVMCounters,
				loginData["counters"].(map[string]*types.PerfCounterInfo), vmRefs, vmNames)
		}()

		wg.Wait()

	}

	c.logger.Debug("time to process perfman for vm", "duration_seconds", time.Since(begin).Seconds())

	return errors.Join(commonErr, instanceErr)
}

func emitSnapshots(ch chan<- prometheus.Metric, namespace, vcenter string, vm *mo.VirtualMachine, snapshots []types.VirtualMachineSnapshotTree) {
	for _, snapshot := range snapshots {
		ch <- prometheus.MustNewConstMetric(
			prometheus.NewDesc(
				prometheus.BuildFQName(namespace, vmSubsystem, "snapshot_info"),
				"Unix timestamp of snapshot creation", nil,
				map[string]string{"vmmo": vm.Self.Value, "vm": vm.Summary.Config.Name, "vcenter": vcenter,
					"name": snapshot.Name, "created": snapshot.CreateTime.Format(time.RFC3339),
					"snapshotmo": snapshot.Snapshot.Value},
			), prometheus.GaugeValue, float64(snapshot.CreateTime.Unix()),
		)
		emitSnapshots(ch, namespace, vcenter, vm, snapshot.ChildSnapshotList)
	}
}
