package scyllatest

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// The deployment metadata that MetaClient serves: one region per cloud, two
// instance types in the AWS region and two Scylla versions.
const (
	AWSProviderID int64 = 1
	GCPProviderID int64 = 2

	AWSRegionID int64 = 1
	AWSRegion         = "us-east-1"
	GCPRegionID int64 = 40
	GCPRegion         = "us-central1"

	InstanceID       int64 = 10
	InstanceType           = "i4i.large"
	InstanceDiskSize       = 468
	LargeInstanceID  int64 = 11
	LargeInstance          = "i4i.xlarge"

	DefaultVersionID int64 = 100
	DefaultVersion         = "2025.1.0"
	OtherVersionID   int64 = 101
	OtherVersion           = "2025.2.0"
)

// Instances are the instance types of the AWS region.
var Instances = []model.CloudProviderInstance{
	{ID: InstanceID, ExternalID: InstanceType, CloudProviderID: AWSProviderID, TotalStorage: InstanceDiskSize, Family: "i4i", CPUCount: 2, Memory: 16384},
	{ID: LargeInstanceID, ExternalID: LargeInstance, CloudProviderID: AWSProviderID, TotalStorage: 937, Family: "i4i", CPUCount: 4, Memory: 32768},
}

// MetaClient serves the metadata with ServeMeta and returns Client with Meta
// built from it, as the provider does when metadata is on.
func (s *Server) MetaClient(t testing.TB) *scylla.Client {
	t.Helper()
	s.ServeMeta()
	c := s.Client(t)
	meta, err := scylla.BuildCloudmeta(context.Background(), c)
	if err != nil {
		t.Fatalf("scylla.BuildCloudmeta: %v", err)
	}
	c.Meta = meta
	return c
}

// ServeMeta answers the metadata endpoints and the instance types of the AWS
// region.
func (s *Server) ServeMeta() {
	s.Reply(http.MethodGet, "/deployment/scylla-versions", model.ScyllaVersions{
		DefaultScyllaVersionID: DefaultVersionID,
		ScyllaVersions: []model.ScyllaVersion{
			{ID: DefaultVersionID, Version: DefaultVersion},
			{ID: OtherVersionID, Version: OtherVersion},
		},
	})
	s.Reply(http.MethodGet, "/deployment/cloud-providers", model.CloudProviders{CloudProviders: []model.CloudProvider{
		{ID: AWSProviderID, Name: "AWS"},
		{ID: GCPProviderID, Name: "GCP"},
	}})
	s.Reply(http.MethodGet, fmt.Sprintf("/deployment/cloud-provider/%d/regions", AWSProviderID), model.CloudProviderRegions{
		Regions: []model.CloudProviderRegion{{
			ID: AWSRegionID, ExternalID: AWSRegion, CloudProviderID: AWSProviderID,
			FullName: "US East (N. Virginia)", Continent: "America",
		}},
	})
	s.Reply(http.MethodGet, fmt.Sprintf("/deployment/cloud-provider/%d/regions", GCPProviderID), model.CloudProviderRegions{
		Regions: []model.CloudProviderRegion{{ID: GCPRegionID, ExternalID: GCPRegion, CloudProviderID: GCPProviderID}},
	})
	s.Reply(http.MethodGet, fmt.Sprintf("/deployment/cloud-provider/%d/region/%d", AWSProviderID, AWSRegionID),
		model.CloudProviderInstances{Instances: Instances})
}

// Cluster returns an ACTIVE Standard cluster on AWS with VPC peering, DNS and
// three active nodes of InstanceType in one datacenter, ID id*10.
func Cluster(id int64) *model.Cluster {
	dc := model.Datacenter{
		ID:              id * 10,
		Name:            "AWS_US_EAST_1",
		ClusterID:       id,
		CloudProviderID: AWSProviderID,
		RegionID:        AWSRegionID,
		InstanceID:      InstanceID,
		CIDRBlock:       "172.31.0.0/16",
	}
	c := &model.Cluster{
		ID:                id,
		ClusterName:       fmt.Sprintf("cluster-%d", id),
		Status:            "ACTIVE",
		CloudProviderID:   AWSProviderID,
		UserAPIInterface:  "CQL",
		BroadcastType:     "PRIVATE",
		DNS:               true,
		ReplicationFactor: 3,
		EncryptionMode:    "both",
		ScyllaVersion:     &model.ScyllaVersion{ID: DefaultVersionID, Version: DefaultVersion},
		Region:            &model.CloudProviderRegion{ID: AWSRegionID, ExternalID: AWSRegion},
		Datacenter:        &dc,
		Datacenters:       []model.Datacenter{dc},
		Nodes:             Nodes(id, 3),
	}
	return c
}

// Nodes returns n ACTIVE nodes of cluster clusterID.
func Nodes(clusterID int64, n int) []model.Node {
	nodes := make([]model.Node, 0, n)
	for i := range int64(n) {
		nodes = append(nodes, model.Node{
			ID:        clusterID*100 + i,
			Status:    "ACTIVE",
			DNS:       fmt.Sprintf("node-%d.%d.example.com", i, clusterID),
			PrivateIP: fmt.Sprintf("10.0.0.%d", i+1),
		})
	}
	return nodes
}

// ServeCluster answers the two requests of Client.GetCluster for c: the
// cluster and its datacenter.
func (s *Server) ServeCluster(c *model.Cluster) {
	s.Reply(http.MethodGet, fmt.Sprintf("/account/%d/cluster/%d", AccountID, c.ID), model.ClusterDetails{Cluster: *c})
	s.Reply(http.MethodGet, fmt.Sprintf("/account/%d/cluster/%d/dc/%d", AccountID, c.ID, c.Datacenter.ID), c.Datacenter)
}

// ServeDatacenters answers the datacenters of cluster clusterID, as Cluster
// returns them.
func (s *Server) ServeDatacenters(clusterID int64) {
	s.Reply(http.MethodGet, fmt.Sprintf("/account/%d/cluster/%d/dcs", AccountID, clusterID),
		model.Datacenters{Datacenters: Cluster(clusterID).Datacenters})
}

// ServeZones answers the availability zones of the AWS region in cloud
// account cloudAccountID.
func (s *Server) ServeZones(cloudAccountID int64, zones ...string) {
	ids := make([]map[string]string, 0, len(zones))
	for _, z := range zones {
		ids = append(ids, map[string]string{"id": z})
	}
	s.Reply(http.MethodGet, fmt.Sprintf("/account/%d/cloud-account/%d/region/%d/zones", AccountID, cloudAccountID, AWSRegionID), ids)
}

// ServeRequest answers the poll of cluster request id with status.
func (s *Server) ServeRequest(id, clusterID int64, status string) {
	s.Reply(http.MethodGet, fmt.Sprintf("/account/%d/cluster/request/%d", AccountID, id),
		model.ClusterRequest{ID: id, ClusterID: clusterID, Status: status})
}
