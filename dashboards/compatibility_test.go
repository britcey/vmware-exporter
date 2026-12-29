package dashboards

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type dashboard struct {
	ID     any    `json:"id"`
	UID    string `json:"uid"`
	Panels []struct {
		ID      int `json:"id"`
		Targets []struct {
			RefID string `json:"refId"`
			Expr  string `json:"expr"`
		} `json:"targets"`
	} `json:"panels"`
	Templating struct {
		List []struct {
			Name       string          `json:"name"`
			Type       string          `json:"type"`
			Definition string          `json:"definition"`
			Regex      string          `json:"regex"`
			Query      json.RawMessage `json:"query"`
		} `json:"list"`
	} `json:"templating"`
}

func readDashboard(t *testing.T, path string) dashboard {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var result dashboard
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

var variables = strings.NewReplacer(
	"$__range", "3m", "$__interval", "1m",
	"$hostmolist", "host-1", "$computemo", ".*", "$clustermo", ".*",
	"$datacenter", "DC", "$datastore", "storage", "$vcenter", "vc",
	"$hostmo", "host-1", "$cluster", "cluster", "$dcmo", "dc-1",
	"$vmmo", "vm-1", "$dsmo", "ds-1", "$host", "esx",
	"$job", "vmware", "$top", "5", "$vm", "guest",
)

func TestCompatibilityDashboards(t *testing.T) {
	paths, err := filepath.Glob("vmware-*-view.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("find dashboards: paths=%v err=%v", paths, err)
	}
	dashboards := make(map[string]dashboard)
	uids := make(map[string]bool)
	type rule struct {
		Record string `yaml:"record"`
		Expr   string `yaml:"expr"`
	}
	var rules []rule
	linkPattern := regexp.MustCompile(`(?:^|/)d/([^/]+)/`)
	var links []string
	for _, path := range paths {
		source := readDashboard(t, path)
		compatPath := filepath.Join("compatibility", path)
		compat := readDashboard(t, compatPath)
		content, err := os.ReadFile(compatPath)
		if err != nil {
			t.Fatal(err)
		}
		if compat.UID == "" || compat.UID == source.UID || uids[compat.UID] || compat.ID != nil {
			t.Errorf("%s must have a unique UID and no numeric ID", path)
		}
		uids[compat.UID] = true
		dashboards[path] = compat
		for _, match := range linkPattern.FindAllStringSubmatch(string(content), -1) {
			links = append(links, match[1])
		}
		if len(compat.Panels) != len(source.Panels) {
			t.Errorf("%s has a different number of panels", path)
		}
		sourceTargets := make(map[string]string)
		for _, panel := range source.Panels {
			for _, target := range panel.Targets {
				sourceTargets[fmt.Sprintf("%d/%s", panel.ID, target.RefID)] = target.Expr
			}
		}
		metricName := regexp.MustCompile(`\bvmware_[a-zA-Z0-9_:]+`)
		for _, panel := range compat.Panels {
			for _, target := range panel.Targets {
				key := fmt.Sprintf("%d/%s", panel.ID, target.RefID)
				original, ok := sourceTargets[key]
				if !ok {
					t.Errorf("%s contains unexpected target %s", path, key)
				}
				for _, name := range metricName.FindAllString(original, -1) {
					if !strings.Contains(target.Expr, name+"{") {
						t.Errorf("%s target %s does not query current metric %s", path, key, name)
					}
					if !strings.Contains(target.Expr, " or ") {
						t.Errorf("%s target %s has no legacy alternative", path, key)
					}
				}
				delete(sourceTargets, key)
				if target.Expr != "" {
					rules = append(rules, rule{fmt.Sprintf("panel_%d", len(rules)), variables.Replace(target.Expr)})
				}
			}
		}
		for key := range sourceTargets {
			t.Errorf("%s is missing target %s", path, key)
		}
		for _, variable := range compat.Templating.List {
			if variable.Type != "query" {
				continue
			}
			var query struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(variable.Query, &query); err != nil {
				t.Errorf("%s variable %s has invalid query: %v", path, variable.Name, err)
				continue
			}
			if query.Query != variable.Definition || !strings.HasPrefix(variable.Definition, "query_result(") ||
				!strings.HasSuffix(variable.Definition, ")") || !strings.Contains(variable.Definition, "last_over_time(") ||
				!strings.Contains(variable.Definition, " or ") ||
				!strings.Contains(variable.Regex, `([^"]+)`) {
				t.Errorf("%s variable %s is not a historical query-result variable", path, variable.Name)
				continue
			}
			expr := strings.TrimSuffix(strings.TrimPrefix(variable.Definition, "query_result("), ")")
			rules = append(rules, rule{fmt.Sprintf("variable_%d", len(rules)), variables.Replace(expr)})
		}
		if strings.Contains(string(content), "vmware_compat_") {
			t.Errorf("%s depends on compatibility recording rules", path)
		}
	}
	for _, uid := range links {
		if !uids[uid] {
			t.Errorf("dashboard link points to unknown UID %q", uid)
		}
	}

	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Log("promtool not found; skipping PromQL syntax and behavior checks")
		return
	}
	writeYAML := func(name string, value any) string {
		t.Helper()
		data, err := yaml.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(args ...string) {
		t.Helper()
		output, err := exec.Command(promtool, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("promtool %v: %v\n%s", args, err, output)
		}
	}
	run("check", "rules", writeYAML("queries.yml", map[string]any{
		"groups": []any{map[string]any{"name": "dashboard-query-syntax", "rules": rules}},
	}))

	panel := func(file string, id int, ref string) string {
		t.Helper()
		for _, p := range dashboards[file].Panels {
			if p.ID == id {
				for _, target := range p.Targets {
					if target.RefID == ref {
						return variables.Replace(target.Expr)
					}
				}
			}
		}
		t.Fatalf("missing panel %s/%d/%s", file, id, ref)
		return ""
	}
	variable := func(file, name string) string {
		t.Helper()
		for _, v := range dashboards[file].Templating.List {
			if v.Name == name {
				return variables.Replace(strings.TrimSuffix(strings.TrimPrefix(v.Definition, "query_result("), ")"))
			}
		}
		t.Fatalf("missing variable %s/%s", file, name)
		return ""
	}
	type sample struct {
		Labels string  `yaml:"labels"`
		Value  float64 `yaml:"value"`
	}
	type queryTest struct {
		Expr       string   `yaml:"expr"`
		EvalTime   string   `yaml:"eval_time"`
		ExpSamples []sample `yaml:"exp_samples"`
	}
	check := func(expr, time, labels string, value float64) queryTest {
		return queryTest{expr, time, []sample{{labels, value}}}
	}
	cpu := panel("vmware-vm-view.json", 22, "A")
	memory := panel("vmware-vm-view.json", 3, "A")
	latency := panel("vmware-vm-view.json", 19, "read")
	ready := panel("vmware-vm-view.json", 14, "ready")
	network := panel("vmware-vm-view.json", 18, "receive")
	count := panel("vmware-cluster-view.json", 1093, "A")
	input := []map[string]string{
		{"series": `vmware_vcenter_info{job="vmware",instance="old:9169",vcenter="vc"}`, "values": "1 stale _"},
		{"series": `vmware_vcenter_info{job="vmware",instance="vc"}`, "values": "_ 1 1"},
		{"series": `vmware_folder_info{job="vmware",instance="old:9169",vcenter="vc",foldermo="folder-ds",dcmo="dc-1",dc="datastore"}`, "values": "1 stale _"},
		{"series": `vmware_folder_info{job="vmware",instance="old:9169",vcenter="vc",foldermo="folder-host",dcmo="dc-1",dc="host"}`, "values": "1 stale _"},
		{"series": `vmware_cluster_info{job="vmware",instance="old:9169",vcenter="vc",foldermo="folder-host",cmo="domain-c1",vmwcluster="former"}`, "values": "1 stale _"},
		{"series": `vmware_cluster_info{job="vmware",instance="vc",datacenter_id="dc-1",compute_id="domain-c2",cluster="new"}`, "values": "_ 1 1"},
		{"series": `vmware_datastore_info{job="vmware",instance="old:9169",vcenter="vc",foldermo="folder-ds",dsmo="ds-1",ds="storage",pfinstance="uuid-1",type="VMFS"}`, "values": "1 stale _"},
		{"series": `vmware_datastore_info{job="vmware",instance="vc",datacenter_id="dc-1",datastore_id="ds-1",datastore="storage",datastore_uuid="uuid-1",type="VMFS"}`, "values": "_ 1 1"},
		{"series": `vmware_vm_info{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest",hostmo="host-1"}`, "values": "1 stale _"},
		{"series": `vmware_vm_info{job="vmware",instance="vc",vm_id="vm-1",vm="guest",host_id="host-1"}`, "values": "_ 1 1"},
		{"series": `vmware_vm_powered_on{job="vmware",instance="vc",vm_id="vm-1",vm="guest"}`, "values": "_ 1 1"},
		{"series": `vmware_vm_cpu_corecount{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest",hostmo="host-1"}`, "values": "4 stale _"},
		{"series": `vmware_vm_cpus{job="vmware",instance="vc",vm_id="vm-1",vm="guest"}`, "values": "_ 4 4"},
		{"series": `vmware_vm_cpu_usagemhz_average{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest"}`, "values": "12 stale _"},
		{"series": `vmware_vm_cpu_usage_hertz{job="vmware",instance="vc",vm_id="vm-1",vm="guest"}`, "values": "_ 24000000 24000000"},
		{"series": `vmware_vm_cpu_ready_summation{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest"}`, "values": "1000 stale _"},
		{"series": `vmware_vm_cpu_ready_ratio{job="vmware",instance="vc",vm_id="vm-1",vm="guest"}`, "values": "_ 0.1 0.1"},
		{"series": `vmware_vm_net_bytesRx_average{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest",pfinstance="nic-1"}`, "values": "2 stale _"},
		{"series": `vmware_vm_network_receive_bytes_per_second{job="vmware",instance="vc",vm_id="vm-1",vm="guest",interface="nic-1"}`, "values": "_ 4096 4096"},
		{"series": `vmware_vm_mem_capacity{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest",hostmo="host-1"}`, "values": "256 stale _"},
		{"series": `vmware_vm_memory_capacity_bytes{job="vmware",instance="vc",vm_id="vm-1",vm="guest"}`, "values": "_ 536870912 536870912"},
		{"series": `vmware_vm_datastore_totalReadLatency_average{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest",pfinstance="uuid-1"}`, "values": "12 stale _"},
		{"series": `vmware_vm_datastore_read_latency_seconds{job="vmware",instance="vc",vm_id="vm-1",vm="guest",datastore_uuid="uuid-1"}`, "values": "_ 0.024 0.024"},
	}
	testFile := map[string]any{
		"rule_files":          []string{},
		"evaluation_interval": "1m",
		"tests": []any{map[string]any{
			"interval": "1m", "input_series": input,
			"promql_expr_test": []queryTest{
				check("sum("+cpu+")", "0m", "{}", 12000000),
				check("sum("+cpu+")", "2m", "{}", 24000000),
				check(cpu, "0m", `{instance="vc",job="vmware",vm_id="vm-1",vm="guest"}`, 12000000),
				check(cpu, "2m", `{instance="vc",job="vmware",vm_id="vm-1",vm="guest"}`, 24000000),
				check("sum("+memory+")", "0m", "{}", 268435456),
				check("sum("+memory+")", "2m", "{}", 536870912),
				check("sum("+latency+")", "0m", "{}", 0.012),
				check("sum("+latency+")", "2m", "{}", 0.024),
				check("sum("+ready+")", "0m", "{}", 1.25),
				check("sum("+ready+")", "2m", "{}", 2.5),
				check("sum("+network+")", "0m", "{}", 16384),
				check("sum("+network+")", "2m", "{}", 32768),
				check(count, "0m", "{}", 1),
				check(count, "2m", "{}", 1),
				check(variable("vmware-vcenter-view.json", "vcenter"), "2m", `{instance="vc"}`, 1),
				{variable("vmware-cluster-view.json", "cluster"), "2m", []sample{
					{`{cluster="former"}`, 1}, {`{cluster="new"}`, 1},
				}},
			},
		}, map[string]any{
			"interval": "1m",
			"input_series": []map[string]string{
				{"series": `vmware_vm_cpu_usagemhz_average{job="vmware",instance="old:9169",vcenter="vc",vmmo="vm-1",vm="guest"}`, "values": "12"},
				{"series": `vmware_vm_cpu_usage_hertz{job="vmware",instance="vc",vm_id="vm-1",vm="guest"}`, "values": "24000000"},
			},
			"promql_expr_test": []queryTest{
				check("sum("+cpu+")", "0m", "{}", 24000000),
			},
		}},
	}
	run("test", "rules", writeYAML("query-tests.yml", testFile))
}
