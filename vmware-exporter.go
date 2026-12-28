package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/prezhdarov/prometheus-exporter/pkg/collector"
	"github.com/prezhdarov/prometheus-exporter/pkg/config"
	"github.com/prezhdarov/prometheus-exporter/pkg/exporter"
	vmware "github.com/prezhdarov/vmware-exporter/vmware/api"
	vmwareCollectors "github.com/prezhdarov/vmware-exporter/vmware/collectors"

	"github.com/prometheus/common/promslog"
	"github.com/prometheus/exporter-toolkit/web"
)

const (
	exporterName = "VMware vSphere Exporter"
	namespace    = "vmware"
)

var (
	listenAddress          = flag.String("http.address", ":9169", "Address and port to listen for http connections")
	maxRequests            = flag.Int("prom.maxRequests", 20, "Maximum number of parallel scrape requests. Use 0 to disable.")
	disableExporterTarget  = flag.Bool("disable.exporter.target", false, "Disable default target for /metrics path.")
	disableExporterMetrics = flag.Bool("disable.exporter.metrics", true, "Disable exporter metrics in /metrics path. Always enabled if /metrics target disabled")

	logLevel  = flag.String("log.level", "debug", "Log Level minimums. Available options are: debug,info,warn and error")
	logFormat = flag.String("log.format", "logfmt", "Log output format. Available options are: logfmt and json")

	webConfigFile = flag.String("web.config.file", "", "Path to a file that enables TLS or basic authentication. See https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md")
)

func usage() {
	const s = `
vmware-exporter collects metrics data from VMware vCenter. 
`
	config.Usage(s)
}

func webConfig(listenAddress, configFile *string) *web.FlagConfig {

	listenAddresses := []string{*listenAddress}
	systemSocket := false

	return &web.FlagConfig{WebListenAddresses: &listenAddresses, WebSystemdSocket: &systemSocket, WebConfigFile: configFile}
}

// limitRequests returns a wrapper that shares limit in-flight slots between all the handlers it wraps.
// A limit of 0 or less disables it.
func limitRequests(limit int) func(http.Handler) http.Handler {
	if limit <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	slots := make(chan struct{}, limit)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
				next.ServeHTTP(w, r)
			default:
				http.Error(w, "too many concurrent scrape requests", http.StatusServiceUnavailable)
			}
		})
	}
}

func main() {

	flag.CommandLine.SetOutput(os.Stdout)
	flag.Usage = usage
	modules, err := parseConfiguration(flag.CommandLine, os.Args[1:])
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	logger := promslog.New(config.SetLogger(logFormat, logLevel))

	logger.Debug("exporter target setting", "disabled", *disableExporterTarget)

	vmware.Load(logger)
	collector.RegisterAPI(vmware.NewAPIWithConfig(modules["default"]))

	vmwareCollectors.Load(logger)

	for name, module := range modules {
		if module.Username != "" && module.AllowedTargets == "" {
			logger.Warn("/probe sends these credentials to any requested target, set vmware.allowedTargets to restrict it", "module", name)
		}
	}

	limit := limitRequests(*maxRequests)
	http.Handle("/metrics", limit(exporter.CreateHandler(!*disableExporterMetrics, *disableExporterTarget, *maxRequests, namespace, logger)))
	http.Handle("/probe", limit(probeHandler(modules, logger)))
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte(`
			<head><title>VMware vSphere Exporter</title></head>
			<body>
			<h1>VMware vSphere Exporter</h1>
			<p><a href="/metrics">Metrics</a></p>
			<p><a href="/probe">Probe</a></p>
			</body>
			</html>`)); err != nil {
			logger.Error("failed to write index response", "error", err)
		}
	})

	logger.Info("listening on", "address", *listenAddress)

	server := &http.Server{}

	if err := web.ListenAndServe(server, webConfig(listenAddress, webConfigFile), logger); err != nil {
		logger.Error("listen and serve failed", "error", err)
		os.Exit(1)
	}

}
