package main

import (
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/prezhdarov/prometheus-exporter/pkg/collector"
	"github.com/prezhdarov/prometheus-exporter/pkg/exporter"
	vmware "github.com/prezhdarov/vmware-exporter/vmware/api"
	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/vim25/types"
)

func TestWebConfigUsesListenAddress(t *testing.T) {
	addr := ":9999"
	configFile := "web.yml"

	cfg := webConfig(&addr, &configFile)

	if cfg == nil {
		t.Fatal("webConfig() returned nil")
	}

	if cfg.WebListenAddresses == nil {
		t.Fatal("WebListenAddresses is nil")
	}

	if len(*cfg.WebListenAddresses) != 1 {
		t.Fatalf("expected exactly 1 listen address, got %d", len(*cfg.WebListenAddresses))
	}

	if got := (*cfg.WebListenAddresses)[0]; got != addr {
		t.Fatalf("listen address = %q, want %q", got, addr)
	}

	if cfg.WebSystemdSocket == nil {
		t.Fatal("WebSystemdSocket is nil")
	}

	if *cfg.WebSystemdSocket {
		t.Fatal("WebSystemdSocket = true, want false")
	}

	if cfg.WebConfigFile == nil {
		t.Fatal("WebConfigFile is nil")
	}

	if *cfg.WebConfigFile != configFile {
		t.Fatalf("WebConfigFile = %q, want %q", *cfg.WebConfigFile, configFile)
	}
}

func TestProbeHandlerRejectsDisallowedTarget(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := vmware.DefaultConfig()
	cfg.AllowedTargets = "vcenter.example.com"
	rec := httptest.NewRecorder()

	probeHandler(map[string]vmware.Config{"default": cfg}, logger)(rec, httptest.NewRequest(http.MethodGet, "/probe?target=127.0.0.1:1", nil))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status code = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestLimitRequests(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	limit := limitRequests(1)
	slow := limit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	}))
	other := limit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	status := func() int {
		rec := httptest.NewRecorder()
		other.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Code
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	<-started
	if got := status(); got != http.StatusServiceUnavailable {
		t.Errorf("status while limit reached = %d, want %d", got, http.StatusServiceUnavailable)
	}
	close(release)
	<-done
	if got := status(); got != http.StatusOK {
		t.Errorf("status after release = %d, want %d", got, http.StatusOK)
	}
}

func TestProbeHandlerReturnsBadRequestWithoutTarget(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	rec := httptest.NewRecorder()

	probeHandler(nil, logger)(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status code = %d, want %d", rec.Code, http.StatusBadRequest)
	}

	if !strings.Contains(rec.Body.String(), "target parameter is required") {
		t.Fatalf("response body = %q, want it to contain %q", rec.Body.String(), "target parameter is required")
	}
}

func TestProbeHandlerWithFailedLoginReturnsMetricsPayload(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	req := httptest.NewRequest(http.MethodGet, "/probe?target=127.0.0.1:1", nil)
	rec := httptest.NewRecorder()

	probeHandler(map[string]vmware.Config{"default": vmware.DefaultConfig()}, logger)(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status code = %d, want %d", rec.Code, http.StatusInternalServerError)
	}

	if !strings.Contains(rec.Body.String(), "vmware_exporter_build_info") {
		t.Fatalf("response body = %q, want it to contain %q", rec.Body.String(), "vmware_exporter_build_info")
	}
}

func testFlags(t *testing.T) *flag.FlagSet {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	flag.CommandLine.VisitAll(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "test.") {
			return
		}
		original := f.Value.String()
		t.Cleanup(func() {
			if err := f.Value.Set(original); err != nil {
				t.Errorf("restore flag %s: %v", f.Name, err)
			}
		})
		fs.Var(f.Value, f.Name, f.Usage)
	})
	return fs
}

func configFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestModuleConfigurationPrecedence(t *testing.T) {
	t.Setenv("TEST_vmware_username", "environment")
	t.Setenv("TEST_vmware_password", "environment-password")
	path := configFile(t, `
vmware.username: file-user
vmware.insecureTLS: true
modules:
  default:
    vmware.username: default-user
  dev:
    vmware.username: dev-user
    vmware.password: ""
    vmware.insecureTLS: false
    vmware.interval: 30
`)
	modules, err := parseConfiguration(testFlags(t), []string{
		"-file", path, "-envflag.enable", "-envflag.prefix", "TEST_", "-vmware.username", "cli-user",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := modules["default"]; got.Username != "default-user" || got.Password != "environment-password" || !got.InsecureTLS {
		t.Fatalf("unexpected default settings: %+v", got)
	}
	if got := modules["dev"]; got.Username != "dev-user" || got.Password != "" || got.InsecureTLS || got.Interval != 30 || got.Granularity != 20 {
		t.Fatalf("unexpected dev settings: %+v", got)
	}
}

func TestFlatConfigurationAndDefaultFallback(t *testing.T) {
	t.Setenv("TEST_vmware_username", "environment")
	t.Setenv("TEST_vmware_password", "environment-password")
	path := configFile(t, "vmware.username: file-user\nvmware.schema: http\n")
	modules, err := parseConfiguration(testFlags(t), []string{
		"-file", path, "-envflag.enable", "-envflag.prefix", "TEST_", "-vmware.username", "cli-user",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := modules["default"]
	if len(modules) != 1 || got.Username != "cli-user" || got.Password != "environment-password" || got.Schema != "http" {
		t.Fatalf("unexpected configuration: %+v", got)
	}
}

func TestInvalidModuleConfiguration(t *testing.T) {
	for _, contents := range []string{
		"modules: invalid",
		"modules:\n  dev:\n    collector.vm: false",
		"modules:\n  dev:\n    vmware.insecureTLS: nope",
		"modules:\n  dev:\n    vmware.granularity: 0",
		"modules:\n  dev: []",
		"modules:\n  dev: {}\n  dev: {}",
		"modules:\n  dev:\n    vmware.password:",
		"vmware.granularity: 0",
	} {
		t.Run(strings.ReplaceAll(contents, "\n", "/"), func(t *testing.T) {
			path := configFile(t, contents)
			if _, err := parseConfiguration(testFlags(t), []string{"-file", path}); err == nil {
				t.Fatal("expected invalid configuration to fail")
			}
		})
	}
}

func TestConfigurationErrorsGiveLineWithoutValues(t *testing.T) {
	for _, contents := range []string{
		"modules:\n  dev:\n    vmware.password: [hunter2]",
		"modules:\n  dev:\n    vmware.interval: hunter2",
		"modules:\n  hunter2-dev: hunter2",
		"# comment\nvmware.password: *hunter2",
		"# comment\n\nvmware.interval: hunter2",
		"modules:\n  dev:\n    vmware.password: !!int hunter2",
	} {
		t.Run(strings.ReplaceAll(contents, "\n", "/"), func(t *testing.T) {
			path := configFile(t, contents)
			_, err := parseConfiguration(testFlags(t), []string{"-file", path})
			if err == nil {
				t.Fatal("expected invalid configuration to fail")
			}
			// yaml.v3 does not report a line for unknown anchors.
			if !strings.Contains(contents, "*hunter2") && !strings.Contains(err.Error(), "line ") {
				t.Errorf("error has no line number: %v", err)
			}
			if strings.Contains(strings.ReplaceAll(err.Error(), "hunter2-dev", ""), "hunter2") {
				t.Errorf("error repeats a configured value: %v", err)
			}
		})
	}
}

func TestModuleConfigurationSupportsAnchorsAndAllowedTargets(t *testing.T) {
	path := configFile(t, `
vmware.allowedTargets: global.example.com
modules:
  dev: &shared
    vmware.username: shared-user
  test: *shared
  prod:
    <<: *shared
    vmware.allowedTargets: prod.example.com
`)
	modules, err := parseConfiguration(testFlags(t), []string{"-file", path})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"dev": "global.example.com", "test": "global.example.com", "prod": "prod.example.com"} {
		if got := modules[name]; got.Username != "shared-user" || got.AllowedTargets != want {
			t.Errorf("unexpected %s settings: %+v", name, got)
		}
	}
}

func TestProbeSelectsModulesConcurrently(t *testing.T) {
	model := simulator.VPX()
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	defer model.Remove()
	model.Service.Listen = &url.URL{User: url.UserPassword("dev-user", "dev-password")}
	var loginMutex sync.Mutex
	logins := make(map[string]int)
	model.Service.Context.Map.SessionManager().ValidLogin = func(login *types.Login) bool {
		loginMutex.Lock()
		logins[login.UserName]++
		loginMutex.Unlock()
		return (login.UserName == "dev-user" && login.Password == "dev-password") ||
			(login.UserName == "prod-user" && login.Password == "prod-password")
	}
	server := model.Service.NewServer()
	defer server.Close()
	password, ok := server.URL.User.Password()
	if !ok {
		t.Fatal("missing simulator password")
	}
	valid := vmware.Config{Username: server.URL.User.Username(), Password: password, Schema: server.URL.Scheme, InsecureTLS: true, Interval: 20, Granularity: 20, VCenter: server.URL.Host}
	prod := valid
	prod.Username, prod.Password = "prod-user", "prod-password"
	invalid := valid
	invalid.Password = "incorrect"
	modules := map[string]vmware.Config{"default": valid, "dev": valid, "prod": prod, "bad": invalid}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := probeHandler(modules, logger)

	var wg sync.WaitGroup
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"?target=" + server.URL.Host, http.StatusOK},
		{"?target=" + server.URL.Host + "&module=dev", http.StatusOK},
		{"?target=" + server.URL.Host + "&module=prod", http.StatusOK},
		{"?target=" + server.URL.Host + "&module=bad", http.StatusInternalServerError},
		{"?target=" + server.URL.Host + "&module=missing", http.StatusBadRequest},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest(http.MethodGet, "/probe"+tc.query, nil))
			if rec.Code != tc.want {
				t.Errorf("%s: status = %d, want %d", tc.query, rec.Code, tc.want)
			}
			if tc.want == http.StatusOK && !strings.Contains(rec.Body.String(), "vmware_exporter_build_info") {
				t.Errorf("%s: missing build metric", tc.query)
			}
		}()
	}
	wg.Wait()
	loginMutex.Lock()
	if logins["dev-user"] < 2 || logins["prod-user"] != 1 {
		t.Errorf("module logins were not isolated: %v", logins)
	}
	loginMutex.Unlock()

	collector.RegisterAPI(vmware.NewAPIWithConfig(modules["default"]))
	defer collector.RegisterAPI(vmware.NewAPI())
	rec := httptest.NewRecorder()
	exporter.CreateHandler(false, false, 20, namespace, logger).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "vmware_scrape_collector_duration_seconds") {
		t.Fatalf("default /metrics scrape failed: status %d", rec.Code)
	}
}
