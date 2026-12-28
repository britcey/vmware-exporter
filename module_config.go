package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	vmware "github.com/prezhdarov/vmware-exporter/vmware/api"
	"gopkg.in/yaml.v3"
)

var yamlLine = regexp.MustCompile(`line \d+`)

// yamlError keeps only the line number of a YAML error, as the rest may quote passwords.
func yamlError(message string, err error) error {
	if line := yamlLine.FindString(err.Error()); line != "" {
		return fmt.Errorf("%s at %s", message, line)
	}
	return errors.New(message)
}

type setting struct {
	value string
	line  int
	null  bool
}

func decodeMapping(node *yaml.Node, what string) (map[string]yaml.Node, error) {
	resolved := node
	if node.Kind == yaml.AliasNode {
		resolved = node.Alias
	}
	if resolved.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s must be a YAML mapping (line %d)", what, node.Line)
	}
	var entries map[string]yaml.Node
	if err := resolved.Decode(&entries); err != nil {
		return nil, yamlError("invalid "+what, err)
	}
	return entries, nil
}

func decodeSettings(node *yaml.Node, what string) (map[string]setting, error) {
	entries, err := decodeMapping(node, what)
	if err != nil {
		return nil, err
	}
	settings := make(map[string]setting, len(entries))
	for key, entry := range entries {
		value := &entry
		if entry.Kind == yaml.AliasNode {
			value = entry.Alias
		}
		if value.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("%q in %s must be a single value (line %d)", key, what, entry.Line)
		}
		var text string
		if err := value.Decode(&text); err != nil {
			return nil, fmt.Errorf("invalid value for %q in %s (line %d)", key, what, entry.Line)
		}
		settings[key] = setting{value: text, line: entry.Line, null: value.ShortTag() == "!!null"}
	}
	return settings, nil
}

func parseConfiguration(fs *flag.FlagSet, args []string) (map[string]vmware.Config, error) {
	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	var fileValues map[string]setting
	moduleValues := make(map[string]map[string]setting)
	path := fs.Lookup("file").Value.String()
	if path != "" {
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read configuration file: %w", err)
		}
		var root yaml.Node
		if err := yaml.Unmarshal(content, &root); err != nil {
			return nil, yamlError("parse configuration file: invalid YAML", err)
		}
		if len(root.Content) > 0 && root.Content[0].Tag != "!!null" {
			mapping := root.Content[0]
			if mapping.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("configuration must be a YAML mapping")
			}
			flat := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			var modulesNode *yaml.Node
			for i := 0; i < len(mapping.Content); i += 2 {
				key, value := mapping.Content[i], mapping.Content[i+1]
				if key.Value == "modules" {
					if modulesNode != nil {
						return nil, fmt.Errorf("duplicate modules configuration (line %d)", key.Line)
					}
					modulesNode = value
				} else {
					flat.Content = append(flat.Content, key, value)
				}
			}
			if fileValues, err = decodeSettings(flat, "configuration"); err != nil {
				return nil, err
			}
			if modulesNode != nil {
				entries, err := decodeMapping(modulesNode, "modules")
				if err != nil {
					return nil, err
				}
				for name, node := range entries {
					if name == "" || node.ShortTag() == "!!null" {
						return nil, fmt.Errorf("module name and configuration must not be empty (line %d)", node.Line)
					}
					if moduleValues[name], err = decodeSettings(&node, fmt.Sprintf("module %q", name)); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	var configErr error
	fs.VisitAll(func(f *flag.Flag) {
		if configErr != nil || set[f.Name] {
			return
		}
		if value, ok := fileValues[f.Name]; ok {
			if err := fs.Set(f.Name, value.value); err != nil {
				configErr = fmt.Errorf("invalid configuration value for %q (line %d)", f.Name, value.line)
			}
			set[f.Name] = true
		}
	})
	if configErr != nil {
		return nil, configErr
	}
	enabled, err := strconv.ParseBool(fs.Lookup("envflag.enable").Value.String())
	if err != nil {
		return nil, fmt.Errorf("invalid envflag.enable")
	}
	if enabled {
		fs.VisitAll(func(f *flag.Flag) {
			if configErr != nil || set[f.Name] {
				return
			}
			name := fs.Lookup("envflag.prefix").Value.String() + strings.ReplaceAll(f.Name, ".", "_")
			if value, ok := os.LookupEnv(name); ok {
				if err := fs.Set(f.Name, value); err != nil {
					configErr = fmt.Errorf("invalid environment value for %q", name)
				}
			}
		})
	}
	if configErr != nil {
		return nil, configErr
	}

	base := vmware.DefaultConfig()
	modules := map[string]vmware.Config{"default": base}
	for name, values := range moduleValues {
		cfg := base
		for key, entry := range values {
			if entry.null {
				return nil, fmt.Errorf(`empty value for %q in module %q (line %d): remove it to inherit, or use "" to clear it`, key, name, entry.line)
			}
			value := entry.value
			var err error
			switch key {
			case "vmware.username":
				cfg.Username = value
			case "vmware.password":
				cfg.Password = value
			case "vmware.vcenter":
				cfg.VCenter = value
			case "vmware.allowedTargets":
				cfg.AllowedTargets = value
			case "vmware.schema":
				cfg.Schema = value
			case "vmware.insecureTLS":
				cfg.InsecureTLS, err = strconv.ParseBool(value)
			case "vmware.interval":
				cfg.Interval, err = strconv.Atoi(value)
			case "vmware.granularity":
				cfg.Granularity, err = strconv.Atoi(value)
			default:
				return nil, fmt.Errorf("unknown setting %q in module %q (line %d)", key, name, entry.line)
			}
			if err != nil {
				return nil, fmt.Errorf("invalid value for %q in module %q (line %d)", key, name, entry.line)
			}
		}
		modules[name] = cfg
	}
	// Checked after merging so that setups without any modules are covered too.
	for name, cfg := range modules {
		if cfg.Interval <= 2 || cfg.Granularity <= 0 {
			return nil, fmt.Errorf("module %q requires interval greater than 2 and positive granularity", name)
		}
	}
	return modules, nil
}
