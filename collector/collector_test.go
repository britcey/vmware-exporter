package collector

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	promconfig "github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
	"github.com/vmware/govmomi"
	"github.com/vmware/govmomi/find"
	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/vim25/mo"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

// simulatedVCenter starts a vCenter whose clusters sit in nested folders.
func simulatedVCenter(t *testing.T) (*simulator.Server, *config.Module) {
	t.Helper()
	vpx := simulator.VPX()
	vpx.Folder = 1
	if err := vpx.Create(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vpx.Remove)
	// Serve HTTPS with a self-signed certificate, as a new vCenter does.
	vpx.Service.TLS = new(tls.Config)
	server := vpx.Service.NewServer()
	t.Cleanup(server.Close)

	password, _ := server.URL.User.Password()
	module := &config.Module{
		Username: server.URL.User.Username(), Password: promconfig.Secret(password), Scheme: server.URL.Scheme,
		SampleWindow: model.Duration(time.Minute), Collectors: Names(),
	}
	module.TLSConfig.InsecureSkipVerify = true
	return server, module
}

func probeMetrics(t *testing.T, target string, module *config.Module) map[string][]*dto.Metric {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry := prometheus.NewRegistry()
	registry.MustRegister(NewProbe(context.Background(), target, module, logger))
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	metrics := make(map[string][]*dto.Metric)
	for _, family := range families {
		metrics[family.GetName()] = family.GetMetric()
	}
	return metrics
}

func labels(metric *dto.Metric) map[string]string {
	result := make(map[string]string)
	for _, label := range metric.GetLabel() {
		result[label.GetName()] = label.GetValue()
	}
	return result
}

func TestProbeCollectsInventoryAndPerformance(t *testing.T) {
	server, module := simulatedVCenter(t)

	ctx := context.Background()
	session, err := vsphere.Login(ctx, server.URL.Host, module)
	if err != nil {
		t.Fatal(err)
	}
	vm, err := find.NewFinder(session.Client).VirtualMachineList(ctx, "/...")
	if err != nil {
		t.Fatal(err)
	}
	task, err := vm[0].PowerOff(ctx)
	if err == nil {
		err = task.Wait(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	task, err = vm[0].CreateSnapshot(ctx, "before-upgrade", "", false, false)
	if err == nil {
		err = task.Wait(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Logout(ctx); err != nil {
		t.Fatal(err)
	}

	metrics := probeMetrics(t, server.URL.Host, module)

	if got := metrics["vmware_probe_success"][0].GetGauge().GetValue(); got != 1 {
		t.Fatalf("probe success = %v", got)
	}
	for _, name := range []string{
		"vmware_vcenter_info", "vmware_datacenter_info", "vmware_cluster_info", "vmware_compute_info",
		"vmware_compute_datastore_info", "vmware_datastore_info", "vmware_datastore_provisioned_bytes",
		"vmware_host_info", "vmware_host_memory_capacity_bytes", "vmware_host_cpu_usage_hertz",
		"vmware_host_network_receive_bytes_per_second", "vmware_vm_info", "vmware_vm_datastore_used_bytes",
		"vmware_vm_cpu_usage_hertz", "vmware_vm_network_transmit_bytes_per_second",
	} {
		if len(metrics[name]) == 0 {
			t.Errorf("missing %s", name)
		}
	}

	datacenter := labels(metrics["vmware_datacenter_info"][0])["datacenter_id"]
	for _, name := range []string{"vmware_cluster_info", "vmware_compute_info", "vmware_datastore_info"} {
		for _, metric := range metrics[name] {
			if got := labels(metric)["datacenter_id"]; got != datacenter {
				t.Errorf("%s datacenter_id = %q, want %q", name, got, datacenter)
			}
		}
	}

	if got := labels(metrics["vmware_host_network_receive_bytes_per_second"][0])["interface"]; got == "" {
		t.Error("network metrics have no interface label")
	}

	// Powered off virtual machines keep their inventory but have no performance.
	off := vm[0].Reference().Value
	found := func(name string) bool {
		for _, metric := range metrics[name] {
			if labels(metric)["vm_id"] == off {
				return true
			}
		}
		return false
	}
	for name, want := range map[string]bool{
		"vmware_vm_info": true, "vmware_vm_cpus": true, "vmware_vm_snapshot_created_timestamp_seconds": true,
		"vmware_vm_cpu_usage_hertz": false,
	} {
		if found(name) != want {
			t.Errorf("%s present for powered off VM = %v, want %v", name, !want, want)
		}
	}
}

func TestProbeRunsOnlySelectedCollectorsAndLogsOut(t *testing.T) {
	server, module := simulatedVCenter(t)
	module.Collectors = []string{"datacenter"}

	ctx := context.Background()
	admin, err := govmomi.NewClient(ctx, server.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	sessions := func() int {
		var manager mo.SessionManager
		if err := admin.RetrieveOne(ctx, *admin.ServiceContent.SessionManager, []string{"sessionList"}, &manager); err != nil {
			t.Fatal(err)
		}
		return len(manager.SessionList)
	}
	before := sessions()

	metrics := probeMetrics(t, server.URL.Host, module)

	if len(metrics["vmware_scrape_collector_success"]) != 1 || len(metrics["vmware_host_info"]) != 0 {
		t.Error("unexpected collectors ran")
	}
	if got := sessions(); got != before {
		t.Errorf("sessions after probe = %d, want %d", got, before)
	}
}

func TestProbeVerifiesCertificatesUnlessDisabled(t *testing.T) {
	server, module := simulatedVCenter(t)

	for skip, want := range map[bool]float64{false: 0, true: 1} {
		module.TLSConfig.InsecureSkipVerify = skip
		metrics := probeMetrics(t, server.URL.Host, module)
		if got := metrics["vmware_probe_success"][0].GetGauge().GetValue(); got != want {
			t.Errorf("insecure_skip_verify=%v: probe success = %v, want %v", skip, got, want)
		}
	}
}

func TestProbeReportsFailedLogin(t *testing.T) {
	server, module := simulatedVCenter(t)
	module.PasswordFile = t.TempDir() + "/missing"

	metrics := probeMetrics(t, server.URL.Host, module)

	if got := metrics["vmware_probe_success"][0].GetGauge().GetValue(); got != 0 {
		t.Errorf("probe success = %v, want 0", got)
	}
	if len(metrics["vmware_vcenter_info"]) != 0 {
		t.Error("unexpected vCenter metrics")
	}
}

func TestPerfCounterUnitsMatchVCenter(t *testing.T) {
	server, module := simulatedVCenter(t)
	session, err := vsphere.Login(context.Background(), server.URL.Host, module)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Logout(context.Background()) }()

	for _, list := range [][]perfCounter{computeCounters, hostNetworkCounters, datastoreIOCounters} {
		for _, counter := range list {
			info, ok := session.Counters[counter.counter]
			if !ok {
				t.Errorf("%s: unknown counter", counter.counter)
				continue
			}
			if got := info.UnitInfo.GetElementDescription().Key; got != string(counter.unit) {
				t.Errorf("%s: unit = %q, want %q", counter.counter, got, counter.unit)
			}
			// The suffix of a metric name must state the unit it was converted to.
			suffix := map[unit]string{
				megaHertz: "_hertz", percent: "_ratio", kiloBytes: "_bytes",
				kiloBytesPerSecond: "_bytes_per_second", second: "_seconds",
			}[counter.unit]
			if !strings.HasSuffix(counter.metric, suffix) {
				t.Errorf("%s: metric %s should end in %s", counter.counter, counter.metric, suffix)
			}
		}
	}
}

func TestPerfValueConversion(t *testing.T) {
	for _, tc := range []struct {
		counter perfCounter
		samples []int64
		want    float64
	}{
		{perfCounter{counter: "cpu.latency.average", unit: percent}, []int64{100, 201}, 0.01505},
		{perfCounter{counter: "cpu.ready.summation", unit: millisecond}, []int64{2000}, 0.1},
		{perfCounter{counter: "net.errorsRx.summation", unit: number}, []int64{40, -1}, 2},
		{perfCounter{counter: "mem.active.average", unit: kiloBytes}, []int64{-1, 2}, 2048},
	} {
		value, ok := average(tc.samples)
		if got := value * tc.counter.scale(); !ok || math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("%s %v = %v, want %v", tc.counter.counter, tc.samples, got, tc.want)
		}
	}
	if _, ok := average([]int64{-1}); ok {
		t.Error("missing samples must not produce a value")
	}
}

func TestDatastoreUUID(t *testing.T) {
	for url, want := range map[string]string{
		"ds:///vmfs/volumes/5f0e-4c7a/":    "5f0e-4c7a",
		"ds:///vmfs/volumes/vsan:52ab-9d/": "vsan:52ab-9d",
	} {
		if got := datastoreUUID(url); got != want {
			t.Errorf("datastoreUUID(%q) = %q, want %q", url, got, want)
		}
	}
}
