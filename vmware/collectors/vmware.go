package vmwareCollectors

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/performance"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/types"
)

func Load(logger *slog.Logger) {
	logger.Info("Loading VMware vSphere collector set")
}

func inSlice(slice []string, val *string) bool {
	for _, item := range slice {
		if item == *val {
			return true
		}
	}
	return false
}

func moSliceToString(moSlice []types.ManagedObjectReference) *string {

	var stringList string
	if len(moSlice) > 0 {

		stringList = moSlice[0].Value

		if len(moSlice) > 1 {

			for _, item := range moSlice[1:] {

				stringList = stringList + "," + item.Value
			}
		}
	}

	return &stringList
}

func fetchProperties(ctx context.Context, viewManager *view.Manager, vmwClient *vim25.Client, moTypes, propSpec []string, dataContainer interface{}, logger *slog.Logger) error {

	view, err := viewManager.CreateContainerView(
		ctx, vmwClient.ServiceContent.RootFolder,
		moTypes, true,
	)
	if err != nil {
		return err

	}

	defer func() {
		if err := view.Destroy(ctx); err != nil {
			logger.Error("failed to destroy container view", "error", err)
		}
	}()

	begin := time.Now()

	err = view.Retrieve(ctx, moTypes, propSpec, dataContainer)
	if err != nil {
		return err
	}

	logger.Debug("time to fetch property collector", "types", moTypes, "duration_seconds", time.Since(begin).Seconds())

	return nil

}

func emitPerformanceMetrics(
	ch chan<- prometheus.Metric,
	vcenter, moType, namespace, subsystem, instance string,
	countersSpec map[string]*types.PerfCounterInfo,
	targetNames map[string]string,
	metrics []performance.EntityMetric,
) {
	for _, metric := range metrics {
		labelMap := map[string]string{"vcenter": vcenter}

		switch moType {
		case "HostSystem":
			labelMap["host"] = targetNames[metric.Entity.Value]
			labelMap["hostmo"] = metric.Entity.Value
		case "VirtualMachine":
			labelMap["vm"] = targetNames[metric.Entity.Value]
			labelMap["vmmo"] = metric.Entity.Value
		case "Datastore":
			labelMap["ds"] = targetNames[metric.Entity.Value]
			labelMap["dsmo"] = metric.Entity.Value
		}

		for _, value := range metric.Value {
			if value.Instance != "" {
				labelMap["pfinstance"] = value.Instance
			} else if instance != "" {
				continue
			}

			if len(value.Value) == 0 {
				continue
			}

			if len(value.Value) != len(metric.SampleInfo) {
				continue
			}

			counterInfo, ok := countersSpec[value.Name]
			if !ok {
				continue
			}

			if len(value.Value) == 0 {
				continue
			}

			var avg int64
			for _, subvalue := range value.Value {
				avg += subvalue
			}
			avg = avg / int64(len(value.Value))

			ch <- prometheus.MustNewConstMetric(
				prometheus.NewDesc(
					prometheus.BuildFQName(
						namespace,
						subsystem,
						strings.ReplaceAll(value.Name, ".", "_"),
					),
					fmt.Sprintf(
						"%s in %s ",
						counterInfo.UnitInfo.GetElementDescription().Label,
						counterInfo.NameInfo.GetElementDescription().Summary,
					),
					nil,
					labelMap,
				),
				prometheus.GaugeValue,
				float64(avg),
			)
		}
	}
}

func scrapePerformance(ctx context.Context, ch chan<- prometheus.Metric, logger *slog.Logger, sampleCount, sampleInterval int32,
	perfManager *performance.Manager, vcenter, moType, namespace, subsystem, instance string,
	counters []string, countersSpec map[string]*types.PerfCounterInfo,
	targetRefs []types.ManagedObjectReference, targetNames map[string]string) error {
	if len(targetRefs) == 0 {
		logger.Debug("no targets for perfman scrape", "type", moType)
		return nil
	}

	if perfManager == nil {
		return fmt.Errorf("nil performance manager for %s", moType)
	}

	logger.Debug("gathering perfman metrics", "target_ref", targetRefs[0], "type", moType)

	begin := time.Now()

	requestedCounters := len(counters)
	supportedCounters := make([]string, 0, requestedCounters)
	for _, counter := range counters {
		if _, ok := countersSpec[counter]; ok {
			supportedCounters = append(supportedCounters, counter)
			continue
		}

		logger.Debug("performance counter not available, skipping", "counter", counter, "type", moType)
	}

	if len(supportedCounters) == 0 {
		logger.Debug("no supported performance counters for scrape", "type", moType, "requested_counters", requestedCounters)
		return nil
	}

	spec := types.PerfQuerySpec{
		MaxSample:  sampleCount,                                // Number of samples to fetch - if samples are fetched every 20s only one is needed.
		MetricId:   []types.PerfMetricId{{Instance: instance}}, //Instance takes either null string or * (or in fact any name of an performance manager metric instance)
		IntervalId: sampleInterval,                             // 20 seconds
	}

	sample, err := perfManager.SampleByName(ctx, spec, supportedCounters, targetRefs)
	if err != nil {
		return fmt.Errorf("sampling %s performance metrics: %w", moType, err)
	}

	metrics, err := perfManager.ToMetricSeries(ctx, sample)
	if err != nil {
		return fmt.Errorf("converting %s performance samples: %w", moType, err)
	}

	logger.Debug("time to fetch perfman samples", "type", moType, "duration_seconds", time.Since(begin).Seconds())

	begin = time.Now()

	emitPerformanceMetrics(
		ch,
		vcenter,
		moType,
		namespace,
		subsystem,
		instance,
		countersSpec,
		targetNames,
		metrics,
	)

	logger.Debug("time to process perfman metrics", "type", moType, "duration_seconds", time.Since(begin).Seconds())

	return nil
}
