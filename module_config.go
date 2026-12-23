package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	vmware "github.com/prezhdarov/vmware-exporter/vmware/api"
	"gopkg.in/yaml.v3"
)

func parseConfiguration(fs *flag.FlagSet, args []string) (map[string]vmware.Config, error) {
	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	fileValues := make(map[string]string)
	moduleValues := make(map[string]map[string]string)
	path := fs.Lookup("file").Value.String()
	if path != "" {
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read configuration file: %w", err)
		}
		var root yaml.Node
		if err := yaml.Unmarshal(content, &root); err != nil {
			return nil, fmt.Errorf("parse configuration file: %w", err)
		}
		if len(root.Content) > 0 && root.Content[0].Tag != "!!null" {
			mapping := root.Content[0]
			if mapping.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("configuration must be a YAML mapping")
			}
			flat := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			seenModules := false
			for i := 0; i < len(mapping.Content); i += 2 {
				key, value := mapping.Content[i], mapping.Content[i+1]
				if key.Value == "modules" {
					if seenModules {
						return nil, fmt.Errorf("duplicate modules configuration")
					}
					seenModules = true
					if value.Kind != yaml.MappingNode {
						return nil, fmt.Errorf("modules must be a YAML mapping")
					}
					if err := value.Decode(&moduleValues); err != nil {
						return nil, fmt.Errorf("invalid modules configuration")
					}
				} else {
					flat.Content = append(flat.Content, key, value)
				}
			}
			if err := flat.Decode(&fileValues); err != nil {
				return nil, fmt.Errorf("invalid flat configuration")
			}
		}
	}

	var configErr error
	fs.VisitAll(func(f *flag.Flag) {
		if configErr != nil || set[f.Name] {
			return
		}
		if value, ok := fileValues[f.Name]; ok {
			if err := fs.Set(f.Name, value); err != nil {
				configErr = fmt.Errorf("invalid configuration value for %q", f.Name)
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
		prefix := fs.Lookup("envflag.prefix").Value.String()
		fs.VisitAll(func(f *flag.Flag) {
			if configErr != nil || set[f.Name] {
				return
			}
			name := prefix + strings.ReplaceAll(f.Name, ".", "_")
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
		if name == "" || values == nil {
			return nil, fmt.Errorf("module name and configuration must not be empty")
		}
		cfg := base
		for key, value := range values {
			var err error
			switch key {
			case "vmware.username":
				cfg.Username = value
			case "vmware.password":
				cfg.Password = value
			case "vmware.vcenter":
				cfg.VCenter = value
			case "vmware.schema":
				cfg.Schema = value
			case "vmware.insecureTLS":
				cfg.InsecureTLS, err = strconv.ParseBool(value)
			case "vmware.interval":
				cfg.Interval, err = strconv.Atoi(value)
			case "vmware.granularity":
				cfg.Granularity, err = strconv.Atoi(value)
			default:
				return nil, fmt.Errorf("unknown setting %q in module %q", key, name)
			}
			if err != nil {
				return nil, fmt.Errorf("invalid value for %q in module %q", key, name)
			}
		}
		if cfg.Interval <= 2 || cfg.Granularity <= 0 {
			return nil, fmt.Errorf("module %q requires interval greater than 2 and positive granularity", name)
		}
		modules[name] = cfg
	}
	return modules, nil
}
