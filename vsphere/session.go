// Package vsphere manages short-lived vCenter sessions.
package vsphere

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	promconfig "github.com/prometheus/common/config"
	"github.com/vmware/govmomi/performance"
	"github.com/vmware/govmomi/session"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25"
	"github.com/vmware/govmomi/vim25/soap"
	"github.com/vmware/govmomi/vim25/types"

	"github.com/britcey/vmware-exporter/config"
)

const logoutTimeout = 5 * time.Second

// Session is an authenticated connection to one vCenter.
type Session struct {
	Client   *vim25.Client
	Perf     *performance.Manager
	Counters map[string]*types.PerfCounterInfo
}

// Login connects to target with the credentials of module.
func Login(ctx context.Context, target string, module *config.Module) (*Session, error) {
	password, err := module.ReadPassword()
	if err != nil {
		return nil, err
	}
	tlsConfig, err := promconfig.NewTLSConfig(&module.TLSConfig)
	if err != nil {
		return nil, fmt.Errorf("tls_config: %w", err)
	}

	endpoint := &url.URL{Scheme: module.Scheme, Host: target, Path: vim25.Path}
	soapClient := soap.NewClient(endpoint, tlsConfig.InsecureSkipVerify)
	transport := soapClient.DefaultTransport()
	transport.TLSClientConfig = tlsConfig
	// govmomi's own dialer ignores the context, which would let a hung vCenter outlast the probe.
	transport.DialTLSContext = nil

	client, err := vim25.NewClient(ctx, soapClient)
	if err != nil {
		transport.CloseIdleConnections()
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := session.NewManager(client).Login(ctx, url.UserPassword(module.Username, password)); err != nil {
		transport.CloseIdleConnections()
		return nil, fmt.Errorf("login: %w", err)
	}

	s := &Session{Client: client, Perf: performance.NewManager(client)}
	if s.Counters, err = s.Perf.CounterInfoByName(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("list performance counters: %w", err), s.Logout(ctx))
	}
	return s, nil
}

// Logout ends the session, even if ctx has already expired.
func (s *Session) Logout(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), logoutTimeout)
	defer cancel()
	defer s.Client.CloseIdleConnections()
	return session.NewManager(s.Client).Logout(ctx)
}

// Retrieve loads the given properties of every object of a kind, subtypes included, into dst.
func (s *Session) Retrieve(ctx context.Context, kind string, properties []string, dst any) (err error) {
	v, err := view.NewManager(s.Client).CreateContainerView(ctx, s.Client.ServiceContent.RootFolder, []string{kind}, true)
	if err != nil {
		return fmt.Errorf("create %s view: %w", kind, err)
	}
	defer func() {
		if destroyErr := v.Destroy(ctx); destroyErr != nil && err == nil {
			err = fmt.Errorf("destroy %s view: %w", kind, destroyErr)
		}
	}()

	if err := v.Retrieve(ctx, []string{kind}, properties, dst); err != nil {
		return fmt.Errorf("retrieve %s: %w", kind, err)
	}
	return nil
}
