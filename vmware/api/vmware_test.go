package vmware

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/vmware/govmomi"
	"github.com/vmware/govmomi/performance"
	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

func TestLogoutWithoutSessionReturnsNil(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	vm := NewAPI()

	err := vm.Logout(map[string]interface{}{}, logger)
	if err != nil {
		t.Fatalf("Logout() returned error: %v", err)
	}
}

func TestLogoutEndsVCenterSession(t *testing.T) {
	model := simulator.VPX()
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	defer model.Remove()
	server := model.Service.NewServer()
	defer server.Close()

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

	password, _ := server.URL.User.Password()
	api := NewAPIWithConfig(Config{
		Username: server.URL.User.Username(), Password: password,
		Schema: server.URL.Scheme, InsecureTLS: true, Interval: 20, Granularity: 20,
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	data, err := api.Login(server.URL.Host, logger)
	if err != nil {
		t.Fatal(err)
	}
	if got := sessions(); got != before+1 {
		t.Fatalf("sessions after login = %d, want %d", got, before+1)
	}

	// A scrape that ran out of time must still be able to log out.
	data["cancel"].(context.CancelFunc)()
	if err := api.Logout(data, logger); err != nil {
		t.Fatalf("Logout() returned error: %v", err)
	}
	if got := sessions(); got != before {
		t.Fatalf("sessions after logout = %d, want %d", got, before)
	}
}

func TestAllowsTarget(t *testing.T) {
	restricted := Config{AllowedTargets: "vc1.example.com, vc2.example.com:8443"}
	for _, tc := range []struct {
		config Config
		target string
		want   bool
	}{
		{Config{}, "anything.example.com", true},
		{restricted, "vc1.example.com", true},
		{restricted, "vc2.example.com:8443", true},
		{restricted, "vc2.example.com", false},
		{restricted, "vc1.example.com@evil.example.com", false},
		{restricted, "evil.example.com", false},
	} {
		if got := tc.config.AllowsTarget(tc.target); got != tc.want {
			t.Errorf("AllowsTarget(%q) with %q = %v, want %v", tc.target, tc.config.AllowedTargets, got, tc.want)
		}
	}
}

func restoreVMwareFlags(t *testing.T) {
	t.Helper()

	oldUser := *vmwUser
	oldPassword := *vmwPasswd
	oldVCenter := *vCenter
	oldSchema := *vmwSchema
	oldTLS := *vmwTLS
	oldInterval := *vmwInterval
	oldGranularity := *vmGranularity

	t.Cleanup(func() {
		*vmwUser = oldUser
		*vmwPasswd = oldPassword
		*vCenter = oldVCenter
		*vmwSchema = oldSchema
		*vmwTLS = oldTLS
		*vmwInterval = oldInterval
		*vmGranularity = oldGranularity
	})
}

func TestLoginUsesDefaultVCenterWhenTargetEmpty(t *testing.T) {
	restoreVMwareFlags(t)

	*vCenter = "127.0.0.1:1"
	*vmwSchema = "https"
	*vmwTLS = true
	*vmwInterval = 20

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	vm := NewAPI()

	loginData, err := vm.Login("", logger)
	if err == nil {
		t.Fatal("expected Login() to return an error")
	}

	if got := loginData["target"]; got != *vCenter {
		t.Fatalf("target = %v, want %q", got, *vCenter)
	}
}

func TestLoginReturnsErrorWhenGovmomiLoginFails(t *testing.T) {
	restoreVMwareFlags(t)

	*vmwSchema = "https"
	*vmwTLS = true
	*vmwInterval = 20

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	vm := NewAPI()

	loginData, err := vm.Login("127.0.0.1:1", logger)
	if err == nil {
		t.Fatal("expected Login() to return an error")
	}

	if got := loginData["target"]; got != "127.0.0.1:1" {
		t.Fatalf("target = %v, want %q", got, "127.0.0.1:1")
	}
}

func TestGovmomiLoginSetsRequiredFields(t *testing.T) {
	restoreVMwareFlags(t)

	model := simulator.VPX()
	defer model.Remove()

	if err := model.Create(); err != nil {
		t.Fatalf("failed to create simulator model: %v", err)
	}

	server := model.Service.NewServer()
	defer server.Close()

	if server.URL.User == nil {
		t.Fatal("simulator URL is missing credentials")
	}

	password, ok := server.URL.User.Password()
	if !ok {
		t.Fatal("simulator URL is missing password")
	}

	*vmwUser = server.URL.User.Username()
	*vmwPasswd = password
	*vmwSchema = server.URL.Scheme
	*vmwTLS = true
	*vmwInterval = 60
	*vmGranularity = 20

	loginData := map[string]interface{}{
		"target": server.URL.Host,
	}

	if err := govmomiLoginWithConfig(loginData, DefaultConfig()); err != nil {
		t.Fatalf("govmomiLoginWithConfig() returned error: %v", err)
	}

	if _, ok := loginData["ctx"].(context.Context); !ok {
		t.Fatalf("ctx type = %T, want context.Context", loginData["ctx"])
	}

	cancel, ok := loginData["cancel"].(context.CancelFunc)
	if !ok {
		t.Fatalf("cancel type = %T, want context.CancelFunc", loginData["cancel"])
	}
	defer cancel()

	if _, ok := loginData["client"].(*vim25.Client); !ok {
		t.Fatalf("client type = %T, want *vim25.Client", loginData["client"])
	}

	if _, ok := loginData["view"].(*view.Manager); !ok {
		t.Fatalf("view type = %T, want *view.Manager", loginData["view"])
	}

	if _, ok := loginData["perf"].(*performance.Manager); !ok {
		t.Fatalf("perf type = %T, want *performance.Manager", loginData["perf"])
	}

	counters, ok := loginData["counters"].(map[string]*types.PerfCounterInfo)
	if !ok {
		t.Fatalf("counters type = %T, want map[string]*types.PerfCounterInfo", loginData["counters"])
	}

	if len(counters) == 0 {
		t.Fatal("expected counters to be populated")
	}

	// The sampling interval follows the granularity, not the collection interval.
	if got := loginData["interval"]; got != int32(20) {
		t.Fatalf("interval = %v, want %d", got, int32(20))
	}

	if got := loginData["samples"]; got != int32(3) {
		t.Fatalf("samples = %v, want %d", got, int32(3))
	}
}

func TestConfiguredLoginUsesRequestSettings(t *testing.T) {
	model := simulator.VPX()
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	defer model.Remove()
	server := model.Service.NewServer()
	defer server.Close()
	password, ok := server.URL.User.Password()
	if !ok {
		t.Fatal("simulator URL is missing password")
	}
	cfg := Config{
		Username: server.URL.User.Username(), Password: password, VCenter: "unused",
		Schema: server.URL.Scheme, InsecureTLS: true, Interval: 30, Granularity: 10,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	data, err := NewAPIWithConfig(cfg).Login(server.URL.Host, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer data["cancel"].(context.CancelFunc)()
	if data["target"] != server.URL.Host || data["interval"] != int32(10) || data["samples"] != int32(3) {
		t.Fatalf("incorrect target or sampling settings: target=%v interval=%v samples=%v", data["target"], data["interval"], data["samples"])
	}
}
