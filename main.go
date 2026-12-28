// Command vmware-exporter exposes VMware vCenter metrics to Prometheus.
package main

import (
	_ "embed"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	versioncollector "github.com/prometheus/client_golang/prometheus/collectors/version"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/promslog"
	promslogflag "github.com/prometheus/common/promslog/flag"
	"github.com/prometheus/common/version"
	"github.com/prometheus/exporter-toolkit/web"
	webflag "github.com/prometheus/exporter-toolkit/web/kingpinflag"

	"github.com/britcey/vmware-exporter/collector"
	"github.com/britcey/vmware-exporter/config"
)

const exporterName = "vmware_exporter"

//go:embed VERSION
var versionFile string

func init() {
	if version.Version == "" {
		version.Version = strings.TrimSpace(versionFile)
	}
}

func main() {
	var (
		configFile    = kingpin.Flag("config.file", "Path to the configuration file.").Default("vmware.yml").String()
		configCheck   = kingpin.Flag("config.check", "Validate the configuration file and exit.").Bool()
		metricsPath   = kingpin.Flag("web.telemetry-path", "Path under which to expose the exporter's own metrics.").Default("/metrics").String()
		maxConcurrent = kingpin.Flag("probe.max-concurrent", "Maximum number of concurrent probes, 0 disables the limit.").Default("20").Int()
		timeoutOffset = kingpin.Flag("probe.timeout-offset", "Time subtracted from the Prometheus scrape timeout to leave room for the response.").Default("500ms").Duration()
		webConfig     = webflag.AddFlags(kingpin.CommandLine, ":9169")
		logConfig     = &promslog.Config{}
	)
	promslogflag.AddFlags(kingpin.CommandLine, logConfig)
	kingpin.Version(version.Print(exporterName))
	kingpin.HelpFlag.Short('h')
	kingpin.Parse()
	logger := promslog.New(logConfig)

	cfg, err := config.Load(*configFile, collector.Names())
	if err != nil {
		logger.Error("invalid configuration", "file", *configFile, "err", err)
		os.Exit(1)
	}
	if *configCheck {
		logger.Info("configuration is valid", "file", *configFile)
		return
	}
	logger.Info("starting "+exporterName, "version", version.Info(), "build_context", version.BuildContext())

	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		versioncollector.NewCollector(exporterName),
	)

	mux := http.NewServeMux()
	mux.Handle(*metricsPath, promhttp.InstrumentMetricHandler(registry, promhttp.HandlerFor(registry, promhttp.HandlerOpts{})))
	mux.Handle("/probe", instrumentProbes(registry, limitRequests(*maxConcurrent, probeHandler(cfg, *timeoutOffset, logger))))
	mux.HandleFunc("/-/healthy", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("Healthy\n"))
	})
	if *metricsPath != "/" {
		landingPage, err := web.NewLandingPage(web.LandingConfig{
			Name:        "VMware vCenter Exporter",
			Description: "Prometheus exporter for VMware vCenter",
			Version:     version.Info(),
			Form: web.LandingForm{
				Action: "/probe",
				Inputs: []web.LandingFormInput{
					{Label: "Target", Type: "text", Name: "target", Placeholder: "vcenter.example.com"},
					{Label: "Module", Type: "text", Name: "module", Value: "default"},
				},
			},
			Links: []web.LandingLinks{{Address: *metricsPath, Text: "Exporter metrics"}},
		})
		if err != nil {
			logger.Error("failed to create landing page", "err", err)
			os.Exit(1)
		}
		mux.Handle("/{$}", landingPage)
	}

	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	if err := web.ListenAndServe(server, webConfig, logger); err != nil {
		logger.Error("server failed", "err", err)
		os.Exit(1)
	}
}
