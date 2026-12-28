// Package collector turns the state of a vCenter into Prometheus metrics.
package collector

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

const namespace = "vmware"

type collectFunc func(context.Context, *vsphere.Session, *config.Module, chan<- prometheus.Metric) error

var collectors = map[string]collectFunc{
	"cluster":    collectClusters,
	"datacenter": collectDatacenters,
	"datastore":  collectDatastores,
	"host":       collectHosts,
	"vm":         collectVMs,
}

// Names returns the names of all collectors.
func Names() []string {
	return slices.Sorted(maps.Keys(collectors))
}

var (
	probeSuccessDesc  = newDesc("probe", "success", "Whether the login and every collector succeeded.")
	probeDurationDesc = newDesc("probe", "duration_seconds", "Time taken by the whole probe.")
	successDesc       = newDesc("scrape", "collector_success", "Whether a collector succeeded.", "collector")
	durationDesc      = newDesc("scrape", "collector_duration_seconds", "Time taken by a collector.", "collector")
	vcenterInfoDesc   = newDesc("vcenter", "info", "vCenter version information.", "version", "build", "patch")
)

func newDesc(subsystem, name, help string, labels ...string) *prometheus.Desc {
	return prometheus.NewDesc(prometheus.BuildFQName(namespace, subsystem, name), help, labels, nil)
}

func gauge(ch chan<- prometheus.Metric, desc *prometheus.Desc, value float64, labelValues ...string) {
	ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labelValues...)
}

func boolValue(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

type probe struct {
	ctx    context.Context
	target string
	module *config.Module
	logger *slog.Logger
}

// NewProbe returns a collector that logs in to target and gathers its metrics when collected.
// It is meant to be used for a single scrape bounded by ctx.
func NewProbe(ctx context.Context, target string, module *config.Module, logger *slog.Logger) prometheus.Collector {
	return &probe{ctx: ctx, target: target, module: module, logger: logger}
}

// Describe sends nothing, which makes this an unchecked collector: the metrics
// depend on the selected module and on what the vCenter supports.
func (p *probe) Describe(chan<- *prometheus.Desc) {}

func (p *probe) Collect(ch chan<- prometheus.Metric) {
	begin := time.Now()
	success := p.run(ch)
	gauge(ch, probeSuccessDesc, boolValue(success))
	gauge(ch, probeDurationDesc, time.Since(begin).Seconds())
}

func (p *probe) run(ch chan<- prometheus.Metric) bool {
	session, err := vsphere.Login(p.ctx, p.target, p.module)
	if err != nil {
		p.logger.Error("probe failed", "err", err)
		return false
	}
	defer func() {
		if err := session.Logout(p.ctx); err != nil {
			p.logger.Warn("logout failed", "err", err)
		}
	}()

	about := session.Client.ServiceContent.About
	gauge(ch, vcenterInfoDesc, 1, about.Version, about.Build, about.PatchLevel)

	var failed atomic.Bool
	var wg sync.WaitGroup
	for _, name := range p.module.Collectors {
		wg.Go(func() {
			begin := time.Now()
			err := collectors[name](p.ctx, session, p.module, ch)
			duration := time.Since(begin).Seconds()
			if err != nil {
				failed.Store(true)
				p.logger.Error("collector failed", "collector", name, "duration_seconds", duration, "err", err)
			} else {
				p.logger.Debug("collector succeeded", "collector", name, "duration_seconds", duration)
			}
			gauge(ch, successDesc, boolValue(err == nil), name)
			gauge(ch, durationDesc, duration, name)
		})
	}
	wg.Wait()
	return !failed.Load()
}
