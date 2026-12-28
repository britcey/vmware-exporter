package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var collectorNames = []string{"host", "vm"}

func load(t *testing.T, content string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vmware.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path, collectorNames)
}

func TestLoadAppliesDefaultsAndAnchors(t *testing.T) {
	cfg, err := load(t, `
modules:
  default: &shared
    username: monitor
    password: secret
    targets: [vc1.example.com, "vc2.example.com:8443"]
  slow:
    <<: *shared
    timeout: 2m
    sample_window: 1m
    collectors: [vm]
`)
	if err != nil {
		t.Fatal(err)
	}
	def, slow := cfg.Modules["default"], cfg.Modules["slow"]
	if def.Scheme != "https" || time.Duration(def.Timeout) != 30*time.Second || def.Samples() != 1 || !slices.Equal(def.Collectors, collectorNames) {
		t.Errorf("unexpected defaults: %+v", def)
	}
	if slow.Username != "monitor" || time.Duration(slow.Timeout) != 2*time.Minute || slow.Samples() != 3 || !slices.Equal(slow.Collectors, []string{"vm"}) {
		t.Errorf("unexpected overrides: %+v", slow)
	}
}

func TestTargetsAreOptional(t *testing.T) {
	cfg, err := load(t, "modules:\n  default:\n    username: u\n    password: p\n")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Modules["default"].AllowsTarget("any.example.com") {
		t.Error("a module without targets must allow any target")
	}
}

func TestPasswordFileIsRelativeToConfigAndRereadable(t *testing.T) {
	cfg, err := load(t, "modules:\n  default:\n    username: u\n    password_file: password\n    targets: [vc]\n")
	if err != nil {
		t.Fatal(err)
	}
	module := cfg.Modules["default"]
	for _, password := range []string{"first ", "rotated"} {
		if err := os.WriteFile(module.PasswordFile, []byte(password+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := module.ReadPassword(); err != nil || got != password {
			t.Errorf("ReadPassword() = %q, %v; want %q", got, err, password)
		}
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	const valid = "modules:\n  default:\n    username: u\n    password: p\n    targets: [vc]\n"
	for name, tc := range map[string]struct{ content, want string }{
		"empty file":       {"", "no modules"},
		"empty module":     {"modules:\n  default:\n", "is empty"},
		"unknown field":    {valid + "    pasword: x\n", "pasword not found"},
		"no username":      {strings.Replace(valid, "username: u", "scheme: http", 1), "username"},
		"no password":      {strings.Replace(valid, "password: p", "scheme: http", 1), "exactly one"},
		"two passwords":    {valid + "    password_file: f\n", "exactly one"},
		"no targets":       {strings.Replace(valid, "targets: [vc]", "targets: []", 1), "targets"},
		"target with user": {strings.Replace(valid, "[vc]", "[vc@evil]", 1), "host or host:port"},
		"target with path": {strings.Replace(valid, "[vc]", "[vc/sdk]", 1), "host or host:port"},
		"bad scheme":       {valid + "    scheme: ftp\n", "scheme"},
		"uneven window":    {valid + "    sample_window: 30s\n", "multiple"},
		"unknown":          {valid + "    collectors: [esxcli]\n", "unknown collector"},
		"duplicate":        {valid + "    collectors: [vm, vm]\n", "twice"},
		"no collectors":    {valid + "    collectors: []\n", "must not be empty"},
	} {
		if _, err := load(t, tc.content); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want it to contain %q", name, err, tc.want)
		}
	}
}

func TestLoadErrorsDoNotRepeatSecrets(t *testing.T) {
	for _, content := range []string{
		"modules:\n  default:\n    password: [hunter2]",
		"modules:\n  default:\n    timeout: hunter2",
		"modules:\n  default: hunter2",
		"modules:\n  default:\n    password: *hunter2",
		"modules:\n  default:\n    password: !!int hunter2",
		"modules:\n  default:\n    tls_config: hunter2",
	} {
		if _, err := load(t, content); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: error = %v", content, err)
		}
	}
}
