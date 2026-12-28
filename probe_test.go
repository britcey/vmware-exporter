package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"github.com/britcey/vmware-exporter/config"
)

func TestProbeHandler(t *testing.T) {
	module := &config.Module{Username: "u", Password: "p", Scheme: "https", Timeout: model.Duration(time.Second), Targets: []string{"127.0.0.1:1"}}
	open := *module
	open.Targets = nil
	cfg := &config.Config{Modules: map[string]*config.Module{"default": module, "open": &open}}
	handler := probeHandler(cfg, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for query, want := range map[string]struct {
		code int
		body string
	}{
		"":                                  {http.StatusBadRequest, "target parameter is required"},
		"target=127.0.0.1:1&module=missing": {http.StatusBadRequest, "unknown module"},
		"target=attacker.example.com":       {http.StatusForbidden, "not allowed"},
		// Without a target list any host is probed, but nothing else.
		"target=127.0.0.1:2&module=open":   {http.StatusOK, "vmware_probe_success 0"},
		"target=u@127.0.0.1:1&module=open": {http.StatusBadRequest, "host or host:port"},
		"target=127.0.0.1/sdk&module=open": {http.StatusBadRequest, "host or host:port"},
		// An unreachable vCenter is a successful scrape of a failed probe.
		"target=127.0.0.1:1": {http.StatusOK, "vmware_probe_success 0"},
	} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/probe?"+query, nil))
		if rec.Code != want.code || !strings.Contains(rec.Body.String(), want.body) {
			t.Errorf("%q: status %d, body %q; want %d containing %q", query, rec.Code, rec.Body.String(), want.code, want.body)
		}
		if strings.Contains(rec.Body.String(), "build_info{branch") {
			t.Errorf("%q: exporter metrics must not appear in /probe", query)
		}
	}
}

func TestProbeTimeout(t *testing.T) {
	for header, want := range map[string]time.Duration{
		"":        30 * time.Second,
		"invalid": 30 * time.Second,
		"10":      9 * time.Second,
		"60":      30 * time.Second,
		"0.5":     30 * time.Second,
	} {
		r := httptest.NewRequest(http.MethodGet, "/probe", nil)
		r.Header.Set("X-Prometheus-Scrape-Timeout-Seconds", header)
		if got := probeTimeout(r, 30*time.Second, time.Second); got != want {
			t.Errorf("header %q: timeout = %v, want %v", header, got, want)
		}
	}
}

func TestLimitRequests(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	handler := limitRequests(1, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
		}
	}))
	status := func() int {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Code
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/slow", nil))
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
