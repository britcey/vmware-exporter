package collector

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/vmware/govmomi/vim25/mo"

	"github.com/britcey/vmware-exporter/config"
	"github.com/britcey/vmware-exporter/vsphere"
)

var (
	clusterInfoDesc          = newDesc("cluster", "info", "Cluster information.", "compute_id", "cluster", "datacenter_id")
	computeInfoDesc          = newDesc("compute", "info", "Standalone (non-clustered) compute resource information.", "compute_id", "compute", "datacenter_id")
	computeDatastoreInfoDesc = newDesc("compute", "datastore_info", "Datastores available to a cluster or standalone compute resource.", "compute_id", "datastore_id")
)

func collectClusters(ctx context.Context, s *vsphere.Session, _ *config.Module, ch chan<- prometheus.Metric) error {
	// Clusters are a subtype of ComputeResource, so one query returns both kinds.
	var resources []mo.ComputeResource
	if err := s.Retrieve(ctx, "ComputeResource", []string{"name", "parent", "datastore"}, &resources); err != nil {
		return err
	}
	datacenterOf, err := datacenterResolver(ctx, s)
	if err != nil {
		return err
	}
	for _, resource := range resources {
		desc := computeInfoDesc
		if resource.Self.Type == "ClusterComputeResource" {
			desc = clusterInfoDesc
		}
		gauge(ch, desc, 1, resource.Self.Value, resource.Name, datacenterOf(resource.Parent))
		for _, datastore := range resource.Datastore {
			gauge(ch, computeDatastoreInfoDesc, 1, resource.Self.Value, datastore.Value)
		}
	}
	return nil
}
