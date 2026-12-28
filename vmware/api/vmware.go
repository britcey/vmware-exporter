package vmware

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/prezhdarov/prometheus-exporter/pkg/collector"

	"github.com/vmware/govmomi/performance"
	"github.com/vmware/govmomi/session"
	"github.com/vmware/govmomi/session/cache"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/soap"
)

var (
	vmwUser       = flag.String("vmware.username", "", "Username to login to vCenter server")
	vmwPasswd     = flag.String("vmware.password", "", "Password for the user above")
	vCenter       = flag.String("vmware.vcenter", "", "vCenter server address in host:port format. This is not the vCenter Management Console")
	vmwSchema     = flag.String("vmware.schema", "https", "Use HTTP or HTTPS")
	vmwTLS        = flag.Bool("vmware.insecureTLS", false, "Trust insecure vCenter TLS (true) or verify (default)")
	vmwInterval   = flag.Int("vmware.interval", 20, "How often data will be collected, in seconds. Scrapes time out 2s sooner.")
	vmGranularity = flag.Int("vmware.granularity", 20, "vCenter performance sampling interval in seconds. Realtime host and VM statistics use 20.")
	vmwTargets    = flag.String("vmware.allowedTargets", "", "Comma-separated targets that /probe may connect to. Empty allows any target.")
)

type Config struct {
	Username, Password, VCenter, Schema string
	AllowedTargets                      string
	InsecureTLS                         bool
	Interval, Granularity               int
}

func DefaultConfig() Config {
	return Config{
		Username: *vmwUser, Password: *vmwPasswd, VCenter: *vCenter, Schema: *vmwSchema,
		InsecureTLS: *vmwTLS, Interval: *vmwInterval, Granularity: *vmGranularity,
		AllowedTargets: *vmwTargets,
	}
}

// AllowsTarget reports whether /probe may send these credentials to target.
func (c Config) AllowsTarget(target string) bool {
	if c.AllowedTargets == "" {
		return true
	}
	return slices.ContainsFunc(strings.Split(c.AllowedTargets, ","), func(allowed string) bool {
		return strings.TrimSpace(allowed) == target
	})
}

type VMware struct {
	config *Config
}

func init() {

	collector.RegisterAPI(NewAPI())

}

func NewAPI() *VMware {

	return &VMware{}
}

func NewAPIWithConfig(config Config) *VMware {
	return &VMware{config: &config}
}

func (vm *VMware) settings() Config {
	if vm.config != nil {
		return *vm.config
	}
	return DefaultConfig()
}

func Load(logger *slog.Logger) {

	logger.Info("Loading VMware vSphere API")

}

func (vm *VMware) Login(target string, logger *slog.Logger) (map[string]interface{}, error) {

	loginData := make(map[string]interface{}, 0)
	cfg := vm.settings()

	if target == "" {

		target = cfg.VCenter

	}

	loginData["target"] = target

	if err := govmomiLoginWithConfig(loginData, cfg); err != nil {
		return loginData, err
	}

	return loginData, nil
}

// Logout ends the vCenter session opened by Login.
func (vm *VMware) Logout(loginData map[string]interface{}, logger *slog.Logger) error {
	client, ok := loginData["client"].(*vim25.Client)
	if !ok {
		return nil
	}
	if cancel, ok := loginData["cancel"].(context.CancelFunc); ok {
		defer cancel()
	}
	return endSession(client, vm.settings())
}

// endSession has its own deadline because the scrape context may already have expired.
func endSession(client *vim25.Client, cfg Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Interval-2)*time.Second)
	defer cancel()
	defer client.CloseIdleConnections()
	return session.NewManager(client).Logout(ctx)
}

// Get satisfies collector.ClientAPI. The collectors use the govmomi client returned by Login instead.
func (vm *VMware) Get(loginData, extraConfig map[string]interface{}, logger *slog.Logger) (interface{}, error) {
	return nil, errors.New("get is not supported")
}

func govmomiLoginWithConfig(loginData map[string]interface{}, cfg Config) error {

	//Prep the url for SOAP login
	urlx, err := soap.ParseURL(fmt.Sprintf("%s://%s%s", cfg.Schema, loginData["target"].(string), vim25.Path))
	if err != nil {
		return fmt.Errorf("soap url err: %s", err)
	}

	urlx.User = url.UserPassword(cfg.Username, cfg.Password)

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Interval-2)*time.Second)

	sessionCache := &cache.Session{URL: urlx, Insecure: cfg.InsecureTLS, Passthrough: true}

	client := new(vim25.Client)

	err = sessionCache.Login(ctx, client, nil)
	if err != nil {
		cancel()
		return fmt.Errorf("login err: %s", err)
	}

	//Property spec Manager
	loginData["view"] = view.NewManager(client)

	//Performance Manager and performance counters
	loginData["perf"] = performance.NewManager(client)
	loginData["counters"], err = loginData["perf"].(*performance.Manager).CounterInfoByName(ctx)
	if err != nil {
		cancel()
		// Logout is never called after a failed Login, so end the session here.
		return errors.Join(fmt.Errorf("perfman counters err: %s", err), endSession(client, cfg))
	}

	loginData["cancel"] = cancel

	//Finally add the context and the govmomi client itself
	loginData["ctx"] = ctx
	loginData["client"] = client
	loginData["interval"] = int32(cfg.Granularity)
	loginData["samples"] = int32(max(cfg.Interval/cfg.Granularity, 1))

	return nil
}
