package main

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prezhdarov/prometheus-exporter/pkg/collector"
	vmware "github.com/prezhdarov/vmware-exporter/vmware/api"
	"github.com/prometheus/client_golang/prometheus"
	versioncollector "github.com/prometheus/client_golang/prometheus/collectors/version"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type probeCollector struct {
	set    collector.CollectorSet
	api    collector.ClientAPI
	target string
	logger *slog.Logger
	failed atomic.Bool
}

func (c *probeCollector) Describe(ch chan<- *prometheus.Desc) {
	c.set.Describe(ch)
}

func (c *probeCollector) Collect(ch chan<- prometheus.Metric) {
	begin := time.Now()
	data, err := c.api.Login(c.target, c.logger)
	if err != nil {
		c.failed.Store(true)
		c.logger.Error("Login failed", "target", c.target, "err", err)
		return
	}
	c.logger.Debug("Login successful", "target", data["target"])
	ch <- prometheus.MustNewConstMetric(c.set.ScrapeMetrics.Duration, prometheus.GaugeValue, time.Since(begin).Seconds(), "login")

	var wg sync.WaitGroup
	var succeeded atomic.Int32
	for name, current := range c.set.Collectors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			err := current.Update(ch, namespace, c.api, data, map[string]string{"": ""})
			duration := time.Since(start)
			success := float64(1)
			if err != nil {
				success = 0
				c.logger.Error("collector failed", "name", name, "duration_seconds", duration.Seconds(), "err", err)
			} else {
				succeeded.Add(1)
				c.logger.Debug("collector scraped successfully", "target", data["target"], "name", name, "duration_seconds", duration.Seconds())
			}
			ch <- prometheus.MustNewConstMetric(c.set.ScrapeMetrics.Duration, prometheus.GaugeValue, duration.Seconds(), name)
			ch <- prometheus.MustNewConstMetric(c.set.ScrapeMetrics.Success, prometheus.GaugeValue, success, name)
		}()
	}
	wg.Wait()
	if len(c.set.Collectors) > 0 && succeeded.Load() == 0 {
		c.failed.Store(true)
	}
	start := time.Now()
	if err := c.api.Logout(data, c.logger); err != nil {
		c.logger.Error("Logout failed", "target", data["target"], "err", err)
	} else {
		c.logger.Debug("Logout successful", "target", data["target"])
	}
	ch <- prometheus.MustNewConstMetric(c.set.ScrapeMetrics.Duration, prometheus.GaugeValue, time.Since(start).Seconds(), "logout")
	ch <- prometheus.MustNewConstMetric(c.set.ScrapeMetrics.Duration, prometheus.GaugeValue, time.Since(begin).Seconds(), "all_collectors")
}

type bufferedResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (b *bufferedResponse) Header() http.Header         { return b.header }
func (b *bufferedResponse) WriteHeader(status int)      { b.status = status }
func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }

func probeHandler(modules map[string]vmware.Config, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if target == "" {
			http.Error(w, "target parameter is required", http.StatusBadRequest)
			return
		}
		name := r.URL.Query().Get("module")
		if name == "" {
			name = "default"
		}
		cfg, ok := modules[name]
		if !ok {
			http.Error(w, "unknown module", http.StatusBadRequest)
			return
		}
		if !cfg.AllowsTarget(target) {
			logger.Warn("rejected probe target", "target", target, "module", name)
			http.Error(w, "target is not allowed for this module", http.StatusForbidden)
			return
		}
		logger.Debug("scraping target", "target", target)
		set, err := collector.NewCollectorSet(namespace, target, map[string]string{"": ""}, logger)
		if err != nil {
			http.Error(w, "could not create metrics handler: "+err.Error(), http.StatusInternalServerError)
			return
		}
		c := &probeCollector{set: set, api: vmware.NewAPIWithConfig(cfg), target: target, logger: logger}
		registry := prometheus.NewRegistry()
		if err := registry.Register(versioncollector.NewCollector(fmt.Sprintf("%s_exporter", namespace))); err != nil {
			http.Error(w, "could not register version collector", http.StatusInternalServerError)
			return
		}
		if err := registry.Register(c); err != nil {
			http.Error(w, "could not register metrics collector", http.StatusInternalServerError)
			return
		}
		handler := promhttp.HandlerFor(prometheus.Gatherers{prometheus.NewRegistry(), registry}, promhttp.HandlerOpts{
			ErrorLog:      slog.NewLogLogger(logger.Handler(), slog.LevelError),
			ErrorHandling: promhttp.ContinueOnError,
		})
		buffer := &bufferedResponse{header: make(http.Header), status: http.StatusOK}
		handler.ServeHTTP(buffer, r)
		for key, values := range buffer.header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		if c.failed.Load() {
			buffer.status = http.StatusInternalServerError
		}
		w.WriteHeader(buffer.status)
		if _, err := w.Write(buffer.body.Bytes()); err != nil {
			logger.Error("failed to write probe response", "error", err)
		}
	}
}
