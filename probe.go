package main

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/britcey/vmware-exporter/collector"
	"github.com/britcey/vmware-exporter/config"
)

// probeHandler serves the metrics of the vCenter named by the target parameter.
func probeHandler(cfg *config.Config, timeoutOffset time.Duration, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if target == "" {
			http.Error(w, "target parameter is required", http.StatusBadRequest)
			return
		}
		if !config.ValidTarget(target) {
			http.Error(w, "target must be a host or host:port", http.StatusBadRequest)
			return
		}
		name := r.URL.Query().Get("module")
		if name == "" {
			name = "default"
		}
		module, ok := cfg.Modules[name]
		if !ok {
			http.Error(w, "unknown module", http.StatusBadRequest)
			return
		}
		if !module.AllowsTarget(target) {
			logger.Warn("rejected probe target", "target", target, "module", name)
			http.Error(w, "target is not allowed for this module", http.StatusForbidden)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), probeTimeout(r, time.Duration(module.Timeout), timeoutOffset))
		defer cancel()

		probeLogger := logger.With("target", target, "module", name)
		registry := prometheus.NewRegistry()
		registry.MustRegister(collector.NewProbe(ctx, target, module, probeLogger))
		promhttp.HandlerFor(registry, promhttp.HandlerOpts{
			ErrorLog:      slog.NewLogLogger(probeLogger.Handler(), slog.LevelError),
			ErrorHandling: promhttp.ContinueOnError,
		}).ServeHTTP(w, r)
	}
}

// probeTimeout returns the module timeout, shortened if Prometheus will give up sooner.
func probeTimeout(r *http.Request, timeout, offset time.Duration) time.Duration {
	seconds, err := strconv.ParseFloat(r.Header.Get("X-Prometheus-Scrape-Timeout-Seconds"), 64)
	if err != nil {
		return timeout
	}
	if scrape := time.Duration(seconds*float64(time.Second)) - offset; scrape > 0 && scrape < timeout {
		return scrape
	}
	return timeout
}

// limitRequests rejects requests beyond limit concurrent ones. A limit of 0 or less disables it.
func limitRequests(limit int, next http.Handler) http.Handler {
	if limit <= 0 {
		return next
	}
	slots := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "too many concurrent probes", http.StatusServiceUnavailable)
		}
	})
}

func instrumentProbes(registry prometheus.Registerer, next http.Handler) http.Handler {
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: exporterName + "_probe_requests_total",
		Help: "Number of probe requests by HTTP status code.",
	}, []string{"code"})
	inFlight := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: exporterName + "_probes_in_flight",
		Help: "Number of probe requests being served.",
	})
	registry.MustRegister(requests, inFlight)
	return promhttp.InstrumentHandlerCounter(requests, promhttp.InstrumentHandlerInFlight(inFlight, next))
}
