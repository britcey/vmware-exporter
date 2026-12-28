// Package config loads the exporter's module configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	promconfig "github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
	"go.yaml.in/yaml/v3"
)

const (
	// SampleInterval is the fixed interval of the ESXi realtime statistics.
	SampleInterval = 20 * time.Second

	defaultTimeout = model.Duration(30 * time.Second)
)

// Config is the content of the configuration file.
type Config struct {
	Modules map[string]*Module `yaml:"modules"`
}

// Module describes how to probe a group of vCenters.
type Module struct {
	Username     string               `yaml:"username"`
	Password     promconfig.Secret    `yaml:"password"`
	PasswordFile string               `yaml:"password_file"`
	Scheme       string               `yaml:"scheme"`
	TLSConfig    promconfig.TLSConfig `yaml:"tls_config"`
	Timeout      model.Duration       `yaml:"timeout"`
	SampleWindow model.Duration       `yaml:"sample_window"`
	// Targets, if set, lists the only addresses these credentials are sent to.
	Targets    []string `yaml:"targets"`
	Collectors []string `yaml:"collectors"`
}

// AllowsTarget reports whether the credentials of the module may be sent to target.
func (m *Module) AllowsTarget(target string) bool {
	return m.Targets == nil || slices.Contains(m.Targets, target)
}

// ValidTarget reports whether target is a plain host or host:port.
func ValidTarget(target string) bool {
	u, err := url.Parse("//" + target)
	return err == nil && target != "" && u.Host == target
}

// ReadPassword returns the password, re-reading password_file so that it can be rotated.
func (m *Module) ReadPassword() (string, error) {
	if m.PasswordFile == "" {
		return string(m.Password), nil
	}
	content, err := os.ReadFile(m.PasswordFile)
	if err != nil {
		return "", fmt.Errorf("read password_file: %w", err)
	}
	return strings.TrimRight(string(content), "\r\n"), nil
}

// Samples is the number of realtime samples covering the sample window.
func (m *Module) Samples() int32 {
	return int32(time.Duration(m.SampleWindow) / SampleInterval)
}

var quoted = regexp.MustCompile("(?s)[`'\"].*[`'\"]")

// Load reads and validates a configuration file. Modules that do not select
// collectors get all of them.
func Load(path string, collectors []string) (*Config, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read configuration file: %w", err)
	}

	cfg := &Config{}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		// YAML errors quote the offending value, which may be a password.
		return nil, fmt.Errorf("parse configuration file: %s", quoted.ReplaceAllString(err.Error(), "<redacted>"))
	}
	if len(cfg.Modules) == 0 {
		return nil, errors.New("configuration defines no modules")
	}

	for name, module := range cfg.Modules {
		if module == nil {
			return nil, fmt.Errorf("module %q is empty", name)
		}
		module.setDefaults(filepath.Dir(path), collectors)
		if err := module.validate(collectors); err != nil {
			return nil, fmt.Errorf("module %q: %w", name, err)
		}
	}
	return cfg, nil
}

func (m *Module) setDefaults(dir string, collectors []string) {
	if m.Scheme == "" {
		m.Scheme = "https"
	}
	if m.Timeout == 0 {
		m.Timeout = defaultTimeout
	}
	if m.SampleWindow == 0 {
		m.SampleWindow = model.Duration(SampleInterval)
	}
	if m.Collectors == nil {
		m.Collectors = slices.Clone(collectors)
	}
	m.TLSConfig.SetDirectory(dir)
	if m.PasswordFile != "" && !filepath.IsAbs(m.PasswordFile) {
		m.PasswordFile = filepath.Join(dir, m.PasswordFile)
	}
}

func (m *Module) validate(collectors []string) error {
	if m.Username == "" {
		return errors.New("username is required")
	}
	if (m.Password == "") == (m.PasswordFile == "") {
		return errors.New("exactly one of password and password_file is required")
	}
	if m.Scheme != "https" && m.Scheme != "http" {
		return errors.New("scheme must be http or https")
	}
	if time.Duration(m.SampleWindow)%SampleInterval != 0 {
		return fmt.Errorf("sample_window must be a multiple of %s", SampleInterval)
	}
	if m.Targets != nil && len(m.Targets) == 0 {
		return errors.New("targets must not be empty, remove it to allow any target")
	}
	for _, target := range m.Targets {
		if !ValidTarget(target) {
			return fmt.Errorf("target %q must be in host or host:port form", target)
		}
	}
	if len(m.Collectors) == 0 {
		return errors.New("collectors must not be empty")
	}
	for i, name := range m.Collectors {
		if !slices.Contains(collectors, name) {
			return fmt.Errorf("unknown collector %q", name)
		}
		if slices.Contains(m.Collectors[:i], name) {
			return fmt.Errorf("collector %q is listed twice", name)
		}
	}
	return nil
}
