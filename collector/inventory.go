package collector

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

var datacenterInfoDesc = newDesc("datacenter", "info", "Datacenter information.", "datacenter_id", "datacenter")

func collectDatacenters(ctx context.Context, s *vsphere.Session, _ *config.Module, ch chan<- prometheus.Metric) error {
	var datacenters []mo.Datacenter
	if err := s.Retrieve(ctx, "Datacenter", []string{"name"}, &datacenters); err != nil {
		return err
	}
	for _, dc := range datacenters {
		gauge(ch, datacenterInfoDesc, 1, dc.Self.Value, dc.Name)
	}
	return nil
}

// datacenterResolver returns a function giving the ID of the datacenter above a
// parent folder, however deeply the folders are nested.
func datacenterResolver(ctx context.Context, s *vsphere.Session) (func(*types.ManagedObjectReference) string, error) {
	var folders []mo.Folder
	if err := s.Retrieve(ctx, "Folder", []string{"parent"}, &folders); err != nil {
		return nil, err
	}
	parents := make(map[types.ManagedObjectReference]*types.ManagedObjectReference, len(folders))
	for _, folder := range folders {
		parents[folder.Self] = folder.Parent
	}
	return func(ref *types.ManagedObjectReference) string {
		for ref != nil {
			if ref.Type == "Datacenter" {
				return ref.Value
			}
			ref = parents[*ref]
		}
		return ""
	}, nil
}
