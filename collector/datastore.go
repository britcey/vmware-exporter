package collector

import (
	"context"
	"path"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/vim25/mo"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

var (
	datastoreInfoDesc        = newDesc("datastore", "info", "Datastore information.", "datastore_id", "datastore", "type", "datastore_uuid", "datacenter_id")
	datastoreCapacityDesc    = newDesc("datastore", "capacity_bytes", "Datastore capacity.", "datastore_id", "datastore")
	datastoreFreeDesc        = newDesc("datastore", "free_bytes", "Datastore available space.", "datastore_id", "datastore")
	datastoreProvisionedDesc = newDesc("datastore", "provisioned_bytes", "Used space plus space promised to thin disks.", "datastore_id", "datastore")
	datastoreAccessibleDesc  = newDesc("datastore", "accessible", "Whether the datastore is accessible.", "datastore_id", "datastore")
)

// datastoreUUID extracts the identifier that host and VM performance counters use for a datastore.
func datastoreUUID(url string) string {
	return path.Base(strings.TrimSuffix(url, "/"))
}

func collectDatastores(ctx context.Context, s *vsphere.Session, _ *config.Module, ch chan<- prometheus.Metric) error {
	var datastores []mo.Datastore
	if err := s.Retrieve(ctx, "Datastore", []string{"summary", "parent"}, &datastores); err != nil {
		return err
	}
	datacenterOf, err := datacenterResolver(ctx, s)
	if err != nil {
		return err
	}
	for _, datastore := range datastores {
		id, summary := datastore.Self.Value, datastore.Summary
		gauge(ch, datastoreInfoDesc, 1, id, summary.Name, summary.Type, datastoreUUID(summary.Url), datacenterOf(datastore.Parent))
		gauge(ch, datastoreCapacityDesc, float64(summary.Capacity), id, summary.Name)
		gauge(ch, datastoreFreeDesc, float64(summary.FreeSpace), id, summary.Name)
		gauge(ch, datastoreProvisionedDesc, float64(summary.Capacity-summary.FreeSpace+summary.Uncommitted), id, summary.Name)
		gauge(ch, datastoreAccessibleDesc, boolValue(summary.Accessible), id, summary.Name)
	}
	return nil
}
