package collector

import (
	"context"
	"fmt"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/vim25/types"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

// unit is the unit vCenter reports a counter in.
type unit string

const (
	megaHertz          unit = "megaHertz"
	percent            unit = "percent"
	kiloBytes          unit = "kiloBytes"
	kiloBytesPerSecond unit = "kiloBytesPerSecond"
	millisecond        unit = "millisecond"
	second             unit = "second"
	number             unit = "number"
)

// perfCounter maps a vCenter performance counter to a metric in base units.
type perfCounter struct {
	counter string
	unit    unit
	metric  string
	help    string
}

// scale converts a raw value to the unit of the metric.
func (c perfCounter) scale() float64 {
	scale := map[unit]float64{
		megaHertz:          1e6,
		percent:            1e-4, // vCenter reports hundredths of a percent; metrics are ratios.
		kiloBytes:          1024,
		kiloBytesPerSecond: 1024,
		millisecond:        1e-3,
		second:             1,
		number:             1,
	}[c.unit]
	// Summations are totals per sample, so divide by its length to get a rate.
	if strings.HasSuffix(c.counter, ".summation") {
		scale /= config.SampleInterval.Seconds()
	}
	return scale
}

var (
	computeCounters = []perfCounter{
		{"cpu.usagemhz.average", megaHertz, "cpu_usage_hertz", "CPU usage."},
		{"cpu.demand.average", megaHertz, "cpu_demand_hertz", "CPU demand."},
		{"cpu.entitlement.latest", megaHertz, "cpu_entitlement_hertz", "CPU resources entitled by the scheduler."},
		{"cpu.latency.average", percent, "cpu_latency_ratio", "Share of time unable to run because of physical CPU contention."},
		{"cpu.readiness.average", percent, "cpu_readiness_ratio", "Share of time ready to run but not scheduled."},
		{"cpu.ready.summation", millisecond, "cpu_ready_ratio", "Ready time per second, summed over all CPUs."},
		{"cpu.costop.summation", millisecond, "cpu_costop_ratio", "Co-stop time per second, summed over all CPUs."},
		{"cpu.maxlimited.summation", millisecond, "cpu_maxlimited_ratio", "Time per second held back by a CPU limit, summed over all CPUs."},
		{"mem.entitlement.average", kiloBytes, "memory_entitlement_bytes", "Memory entitled by the scheduler."},
		{"mem.active.average", kiloBytes, "memory_active_bytes", "Actively used memory."},
		{"mem.shared.average", kiloBytes, "memory_shared_bytes", "Shared memory."},
		{"mem.vmmemctl.average", kiloBytes, "memory_ballooned_bytes", "Memory reclaimed by the balloon driver."},
		{"mem.swapped.average", kiloBytes, "memory_swapped_bytes", "Swapped memory."},
		{"mem.consumed.average", kiloBytes, "memory_consumed_bytes", "Consumed memory."},
		{"sys.uptime.latest", second, "uptime_seconds", "Time since the last start."},
	}

	vmNetworkCounters = []perfCounter{
		{"net.bytesRx.average", kiloBytesPerSecond, "network_receive_bytes_per_second", "Network receive rate."},
		{"net.bytesTx.average", kiloBytesPerSecond, "network_transmit_bytes_per_second", "Network transmit rate."},
	}

	hostNetworkCounters = append([]perfCounter{
		{"net.errorsRx.summation", number, "network_receive_errors_per_second", "Network receive errors."},
		{"net.errorsTx.summation", number, "network_transmit_errors_per_second", "Network transmit errors."},
		{"net.droppedRx.summation", number, "network_receive_drops_per_second", "Received packets dropped."},
		{"net.droppedTx.summation", number, "network_transmit_drops_per_second", "Transmitted packets dropped."},
	}, vmNetworkCounters...)

	datastoreIOCounters = []perfCounter{
		{"datastore.read.average", kiloBytesPerSecond, "datastore_read_bytes_per_second", "Datastore read rate."},
		{"datastore.write.average", kiloBytesPerSecond, "datastore_write_bytes_per_second", "Datastore write rate."},
		{"datastore.numberReadAveraged.average", number, "datastore_read_ops_per_second", "Datastore read operations."},
		{"datastore.numberWriteAveraged.average", number, "datastore_write_ops_per_second", "Datastore write operations."},
		{"datastore.totalReadLatency.average", millisecond, "datastore_read_latency_seconds", "Datastore read latency."},
		{"datastore.totalWriteLatency.average", millisecond, "datastore_write_latency_seconds", "Datastore write latency."},
	}
)

// perfQuery is one performance query: either the aggregate value of each entity,
// or one value per instance (NIC, datastore) when instanceLabel is set.
type perfQuery struct {
	instanceLabel string
	counters      []perfCounter
	descs         map[string]*prometheus.Desc
}

// newPerfQuery declares the metrics of counters, labelled with entityLabels and instanceLabel.
func newPerfQuery(subsystem string, entityLabels []string, instanceLabel string, counters []perfCounter) perfQuery {
	labels := append([]string{}, entityLabels...)
	if instanceLabel != "" {
		labels = append(labels, instanceLabel)
	}
	descs := make(map[string]*prometheus.Desc, len(counters))
	for _, c := range counters {
		descs[c.counter] = newDesc(subsystem, c.metric, c.help, labels...)
	}
	return perfQuery{instanceLabel: instanceLabel, counters: counters, descs: descs}
}

// collect queries the realtime statistics of refs. entityLabels holds the label values of each ref.
func (q perfQuery) collect(ctx context.Context, s *vsphere.Session, module *config.Module, ch chan<- prometheus.Metric,
	refs []types.ManagedObjectReference, entityLabels map[types.ManagedObjectReference][]string) error {
	if len(refs) == 0 {
		return nil
	}

	var names []string
	byName := make(map[string]perfCounter, len(q.counters))
	for _, c := range q.counters {
		if _, ok := s.Counters[c.counter]; ok {
			names = append(names, c.counter)
			byName[c.counter] = c
		}
	}
	if len(names) == 0 {
		return nil
	}

	instance := ""
	if q.instanceLabel != "" {
		instance = "*"
	}
	sample, err := s.Perf.SampleByName(ctx, types.PerfQuerySpec{
		MaxSample:  module.Samples(),
		MetricId:   []types.PerfMetricId{{Instance: instance}},
		IntervalId: int32(config.SampleInterval.Seconds()),
	}, names, refs)
	if err != nil {
		return fmt.Errorf("query performance counters: %w", err)
	}
	entities, err := s.Perf.ToMetricSeries(ctx, sample)
	if err != nil {
		return fmt.Errorf("convert performance samples: %w", err)
	}

	for _, entity := range entities {
		labels, ok := entityLabels[entity.Entity]
		if !ok {
			continue
		}
		for _, series := range entity.Value {
			// A wildcard query also returns the aggregate, which has no instance.
			if (series.Instance == "") != (q.instanceLabel == "") {
				continue
			}
			counter, ok := byName[series.Name]
			if !ok {
				continue
			}
			value, ok := average(series.Value)
			if !ok {
				continue
			}
			values := append([]string{}, labels...)
			if q.instanceLabel != "" {
				values = append(values, series.Instance)
			}
			gauge(ch, q.descs[series.Name], value*counter.scale(), values...)
		}
	}
	return nil
}

// average ignores negative samples, which vCenter uses to mark missing data.
func average(samples []int64) (float64, bool) {
	var sum int64
	var count int
	for _, sample := range samples {
		if sample >= 0 {
			sum += sample
			count++
		}
	}
	if count == 0 {
		return 0, false
	}
	return float64(sum) / float64(count), true
}
