package cluster

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

const (
	clusterPath     = "/account/1/cluster/3"
	requestsPath    = clusterPath + "/request"
	certificatePath = clusterPath + "/certificate"
	createRequestID = 11
)

// standardConfig is the configuration of scyllatest.Cluster(3).
func standardConfig() map[string]any {
	return map[string]any{
		"name":      "cluster-3",
		"cloud":     "AWS",
		"region":    scyllatest.AWSRegion,
		"node_type": scyllatest.InstanceType,
		"min_nodes": 3,
	}
}

// xcloudConfig is the configuration of xcloudCluster.
func xcloudConfig(targetUtilization float64) map[string]any {
	return map[string]any{
		"name":   "cluster-3",
		"cloud":  "AWS",
		"region": scyllatest.AWSRegion,
		"scaling": []any{map[string]any{
			"instance_families": []any{"i4i"},
			"storage_policy":    []any{map[string]any{"min_gb": 100, "target_utilization": targetUtilization}},
		}},
	}
}

func xcloudScaling(targetUtilization float64) *model.Scaling {
	return &model.Scaling{
		Mode:             model.ScalingXCloud,
		InstanceFamilies: []string{"i4i"},
		Policies: &model.ScalingPolicies{
			Storage: &model.ScalingStoragePolicy{Min: 100, TargetUtilization: targetUtilization},
		},
	}
}

func xcloudCluster(targetUtilization float64) *model.Cluster {
	cl := scyllatest.Cluster(3)
	cl.Datacenter.Scaling = xcloudScaling(targetUtilization)
	cl.Datacenters[0].Scaling = cl.Datacenter.Scaling
	return cl
}

// serveRequests answers the request list of cluster 3: create for the
// CREATE_CLUSTER filter and inProgress for the IN_PROGRESS filter.
func serveRequests(srv *scyllatest.Server, create, inProgress []model.ClusterRequest) {
	srv.Handle(http.MethodGet, requestsPath, func(r *http.Request, _ []byte) scyllatest.Response {
		if r.URL.Query().Get("type") == "CREATE_CLUSTER" {
			return scyllatest.Response{Data: create}
		}
		return scyllatest.Response{Data: inProgress}
	})
}

// serveCluster answers everything that a read of cl needs: a completed
// create request, the cluster and no CA certificate.
func serveCluster(srv *scyllatest.Server, cl *model.Cluster) {
	serveRequests(srv, []model.ClusterRequest{{ID: createRequestID, ClusterID: cl.ID, Status: "COMPLETED"}}, nil)
	srv.ServeCluster(cl)
	srv.Error(http.MethodGet, certificatePath, "041201")
}

// importCluster reads cl from its ID alone, as terraform import does.
func importCluster(t *testing.T, srv *scyllatest.Server, c *scylla.Client, cl *model.Cluster) *terraform.InstanceState {
	t.Helper()
	serveCluster(srv, cl)
	state, diags := providertest.Read(t, ResourceCluster(), c, providertest.State("3", nil))
	require.False(t, diags.HasError(), "%v", diags)
	require.NotNil(t, state)
	return state
}

func TestCreateStandardCluster(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.Reply(http.MethodPost, createPath, map[string]any{"requestId": createRequestID})
	srv.ServeRequest(createRequestID, 3, "COMPLETED")
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, certificatePath, model.ClusterCertificate{Format: "PEM", Content: "cert"})

	config := standardConfig()
	config["scylla_version"] = scyllatest.OtherVersion
	config["node_disk_size"] = scyllatest.InstanceDiskSize
	state, diags := providertest.Apply(t, ResourceCluster(), c, nil, config)

	require.False(t, diags.HasError(), "%v", diags)
	posts := srv.CallsTo(http.MethodPost, createPath)
	require.Len(t, posts, 1)
	require.Equal(t, model.ClusterCreateRequest{
		ClusterName:          "cluster-3",
		BroadcastType:        "PRIVATE",
		CidrBlock:            "172.31.0.0/16",
		CloudProviderID:      scyllatest.AWSProviderID,
		RegionID:             scyllatest.AWSRegionID,
		InstanceID:           scyllatest.InstanceID,
		NumberOfNodes:        3,
		ReplicationFactor:    3,
		ScyllaVersionID:      scyllatest.OtherVersionID,
		UserAPIInterface:     "CQL",
		EnableDNSAssociation: true,
		EncryptionAtRest:     &model.EncryptionAtRest{Provider: model.EncryptionProviderScyllaAWS},
		Placement:            "true",
	}, scyllatest.Body[model.ClusterCreateRequest](t, posts[0]))

	require.Equal(t, "3", state.ID)
	for k, want := range map[string]string{
		"request_id":     "11",
		"cluster_id":     "3",
		"node_type":      scyllatest.InstanceType,
		"node_disk_size": "468",
		"node_count":     "3",
		"datacenter":     "AWS_US_EAST_1",
		"status":         "ACTIVE",
		"ca_certificate": "cert",
	} {
		require.Equal(t, want, state.Attributes[k], k)
	}
}

func TestCreateXCloudCluster(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.Reply(http.MethodPost, createPath, map[string]any{"requestId": createRequestID})
	srv.ServeRequest(createRequestID, 3, "COMPLETED")
	srv.ServeCluster(xcloudCluster(0.8))
	srv.Error(http.MethodGet, certificatePath, "041201")

	state, diags := providertest.Apply(t, ResourceCluster(), c, nil, xcloudConfig(0.8))

	require.False(t, diags.HasError(), "%v", diags)
	req := scyllatest.Body[model.ClusterCreateRequest](t, srv.CallsTo(http.MethodPost, createPath)[0])
	require.Equal(t, xcloudScaling(0.8), req.Scaling)
	require.Zero(t, req.InstanceID)
	require.Zero(t, req.NumberOfNodes)

	require.Equal(t, "3", state.ID)
	require.Equal(t, "i4i", state.Attributes["scaling.0.instance_families.0"])
	require.Equal(t, "0.8", state.Attributes["scaling.0.storage_policy.0.target_utilization"])
	require.Equal(t, "0", state.Attributes["min_nodes"])
	require.Empty(t, state.Attributes["node_type"])
}

func TestCreateClusterAvailabilityZones(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.Reply(http.MethodGet, "/account/1/cloud-account", []model.CloudAccount{
		{ID: 5, CloudProviderID: scyllatest.AWSProviderID, Owner: "Customer", State: "ACTIVE"},
		{ID: 6, CloudProviderID: scyllatest.AWSProviderID, Owner: "Scylla", State: "ACTIVE"},
	})
	srv.ServeZones(6, "use1-az1", "use1-az2", "use1-az4")
	srv.Reply(http.MethodPost, createPath, map[string]any{"requestId": createRequestID})
	srv.ServeRequest(createRequestID, 3, "COMPLETED")
	cl := scyllatest.Cluster(3)
	cl.Datacenter.Topology = &model.Topology{Racks: []model.Rack{{ZoneID: "use1-az4"}, {ZoneID: "use1-az1"}}}
	srv.ServeCluster(cl)
	srv.Error(http.MethodGet, certificatePath, "041201")

	config := standardConfig()
	config["availability_zone_ids"] = []any{"use1-az4", "use1-az1"}
	config["replication_factor"] = 2
	config["min_nodes"] = 4
	state, diags := providertest.Apply(t, ResourceCluster(), c, nil, config)

	require.False(t, diags.HasError(), "%v", diags)
	req := scyllatest.Body[model.ClusterCreateRequest](t, srv.CallsTo(http.MethodPost, createPath)[0])
	require.Equal(t, []string{"use1-az1", "use1-az4"}, req.AvailabilityZoneIDs)
	require.Equal(t, int64(2), req.ReplicationFactor)
	require.Equal(t, "2", state.Attributes["availability_zone_ids.#"])
}

// A configuration that the API cannot take fails before the create request.
// The plan checks these values when it knows them, so the test calls the
// create without a plan, as for a value that the plan did not know.
func TestCreateClusterInvalidConfig(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		change  map[string]any
		wantErr string
	}{
		{name: "unknown cloud", change: map[string]any{"cloud": "AZURE"}, wantErr: `unrecognized value "AZURE" for "cloud" attribute`},
		{name: "unknown region", change: map[string]any{"region": "mars-1"}, wantErr: `unrecognized value "mars-1" for "region" attribute: the scylladbcloud_regions data source lists the regions of AWS`},
		{name: "unknown node type", change: map[string]any{"node_type": "i3.metal"}, wantErr: `unsupported node_type "i3.metal" in region us-east-1`},
		{
			name:    "node type with another disk size",
			change:  map[string]any{"node_disk_size": 100},
			wantErr: `unrecognized value combination: "i4i.large" for "node_type" and 100 for "node_disk_size" attributes`,
		},
		{name: "unknown version", change: map[string]any{"scylla_version": "4.0"}, wantErr: `unrecognized value "4.0" for "scylla_version" attribute`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			config := standardConfig()
			for k, v := range tt.change {
				config[k] = v
			}

			r := ResourceCluster()
			d := schema.TestResourceDataRaw(t, r.Schema, config)

			diags := r.CreateContext(context.Background(), d, c)

			require.Len(t, diags, 1)
			require.Equal(t, `Cannot create cluster "cluster-3"`, diags[0].Summary)
			require.Equal(t, tt.wantErr+"\n\n"+diagerr.Configure, diags[0].Detail)
			require.Empty(t, d.Id())
			require.Empty(t, srv.CallsTo(http.MethodPost, createPath))
		})
	}
}

func TestReadCluster(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)

	state := importCluster(t, srv, c, scyllatest.Cluster(3))

	for k, want := range map[string]string{
		"request_id":         "11",
		"name":               "cluster-3",
		"cloud":              "AWS",
		"region":             scyllatest.AWSRegion,
		"node_type":          scyllatest.InstanceType,
		"node_disk_size":     "468",
		"min_nodes":          "3",
		"node_count":         "3",
		"replication_factor": "3",
		"scylla_version":     scyllatest.DefaultVersion,
		"enable_vpc_peering": "true",
		"enable_dns":         "true",
		"cidr_block":         "172.31.0.0/16",
		"node_private_ips.#": "3",
		"ca_certificate":     "",
	} {
		require.Equal(t, want, state.Attributes[k], k)
	}
}

// The API lists the vector search nodes of a cluster in its nodes, without
// a status, a DNS name or a private IP. The node lists must not get an empty
// string for them.
func TestReadClusterSkipsVectorSearchNodes(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	cl := scyllatest.Cluster(3)
	cl.Nodes = scyllatest.Nodes(cl.ID, 1)
	node := cl.Nodes[0]
	serveCluster(srv, cl)
	vectorSearchNode := map[string]any{"id": 400, "nodeType": "vector-search", "publicIp": "203.0.113.1"}
	srv.Reply(http.MethodGet, clusterPath, map[string]any{"cluster": struct {
		model.Cluster
		Nodes []any `json:"nodes"`
	}{*cl, []any{node, vectorSearchNode}}})

	state, diags := providertest.Read(t, ResourceCluster(), c, providertest.State("3", nil))
	require.False(t, diags.HasError(), "%v", diags)

	for name, want := range map[string]string{"node_dns_names": node.DNS, "node_private_ips": node.PrivateIP} {
		require.Equal(t, "1", state.Attributes[name+".#"], name)
		require.Equal(t, want, state.Attributes[fmt.Sprintf("%s.%d", name, schema.HashString(want))], name)
	}
}

// The API gives a DNS name to at most 3 nodes of a datacenter. The other
// nodes have an empty DNS name, which node_dns_names must not get.
func TestReadClusterSkipsEmptyNodeDNSNames(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	cl := scyllatest.Cluster(3)
	cl.Nodes = scyllatest.Nodes(cl.ID, 4)
	cl.Nodes[3].DNS = ""
	serveCluster(srv, cl)

	xfail.Run(t, "empty DNS names are skipped", func(t *xfail.T) {
		state, diags := providertest.Read(t, ResourceCluster(), c, providertest.State("3", nil))
		require.False(t, diags.HasError(), "%v", diags)

		require.Equal(t, "3", state.Attributes["node_dns_names.#"])
		require.NotContains(t, state.Attributes, fmt.Sprintf("node_dns_names.%d", schema.HashString("")))
		require.Equal(t, "4", state.Attributes["node_private_ips.#"])
	})
}

// Read waits for a create that is still running, for example after an
// interrupted apply.
func TestReadClusterWaitsForCreate(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	serveCluster(srv, scyllatest.Cluster(3))
	serveRequests(srv, []model.ClusterRequest{{ID: createRequestID, ClusterID: 3, Status: "IN_PROGRESS"}}, nil)
	srv.Sequence(http.MethodGet, "/account/1/cluster/request/11",
		scyllatest.Response{Data: model.ClusterRequest{ID: createRequestID, Status: "IN_PROGRESS"}},
		scyllatest.Response{Data: model.ClusterRequest{ID: createRequestID, Status: "COMPLETED"}},
	)

	state, diags := providertest.Read(t, ResourceCluster(), c, providertest.State("3", nil))

	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "ACTIVE", state.Attributes["status"])
	require.Len(t, srv.CallsTo(http.MethodGet, "/account/1/cluster/request/11"), 2)
}

// A cluster deleted outside Terraform leaves the state, so that the next plan
// creates it again. The API answers 040001 or status DELETED for a deleted
// cluster.
func TestReadClusterDeleted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		serve func(*scyllatest.Server)
	}{
		{name: "deleted", serve: func(srv *scyllatest.Server) {
			srv.Error(http.MethodGet, requestsPath, "040001")
		}},
		{name: "status DELETED", serve: func(srv *scyllatest.Server) {
			cl := scyllatest.Cluster(3)
			cl.Status = "DELETED"
			serveCluster(srv, cl)
		}},
		{name: "deleted during the create", serve: func(srv *scyllatest.Server) {
			serveRequests(srv, []model.ClusterRequest{{ID: createRequestID, ClusterID: 3, Status: "IN_PROGRESS"}}, nil)
			srv.Error(http.MethodGet, "/account/1/cluster/request/11", "040001")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			tt.serve(srv)

			state, diags := providertest.Read(t, ResourceCluster(), c, providertest.State("3", map[string]string{"name": "cluster-3"}))

			require.False(t, diags.HasError(), "%v", diags)
			require.Nil(t, state)
		})
	}
}

// The API answers CLUSTER_DELETED also while the cluster is PENDING_DELETE.
// Read keeps the cluster until it is DELETED, so that a destroy after a
// destroy that timed out still waits for the delete.
func TestReadClusterDeleteInProgress(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	serveRequests(srv, []model.ClusterRequest{{ID: createRequestID, ClusterID: 3, Status: "COMPLETED"}}, nil)
	srv.Error(http.MethodGet, clusterPath, "CLUSTER_DELETED")

	state, diags := providertest.Read(t, ResourceCluster(), c, providertest.State("3", map[string]string{"name": "cluster-3"}))

	require.False(t, diags.HasError(), "%v", diags)
	require.NotNil(t, state)
	require.Equal(t, "3", state.ID)
}

// Only an answer that the cluster is gone removes it from the state. Any
// other error keeps it.
func TestReadClusterAPIError(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Fail(http.MethodGet, requestsPath, http.StatusInternalServerError, "040023")

	_, diags := providertest.Read(t, ResourceCluster(), srv.MetaClient(t), providertest.State("3", map[string]string{"name": "cluster-3"}))

	require.True(t, diags.HasError())
	require.Equal(t, "Cannot read the create request of cluster 3", diags[0].Summary)
	require.Contains(t, diags[0].Detail, "API error 040023")
}

// The error must not show the requests as Go structs.
func TestReadClusterManyCreateRequests(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, requestsPath, []model.ClusterRequest{{ID: 9, ClusterID: 3}, {ID: 10, ClusterID: 3}})

	_, diags := providertest.Read(t, ResourceCluster(), srv.MetaClient(t), providertest.State("3", map[string]string{"name": "cluster-3"}))

	require.Equal(t, diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  "Cannot read the create request of cluster 3",
		Detail:   "the API sent 2 create requests, but a cluster has 1\n\n" + diagerr.Support,
	}}, diags)
}

func TestUpdateMinNodesResizes(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))

	resized := scyllatest.Cluster(3)
	resized.Nodes = scyllatest.Nodes(3, 6)
	srv.Handle(http.MethodPost, clusterPath+"/resize", func(*http.Request, []byte) scyllatest.Response {
		srv.ServeCluster(resized)
		return scyllatest.Response{Data: model.ClusterRequest{ID: 21, Status: "QUEUED"}}
	})
	srv.ServeRequest(21, 3, "COMPLETED")

	config := standardConfig()
	config["min_nodes"] = 6
	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	resizes := srv.CallsTo(http.MethodPost, clusterPath+"/resize")
	require.Len(t, resizes, 1)
	require.JSONEq(t, `{"dcNodes":[{"dcId":30,"wantedSize":6,"instanceTypeId":10}]}`, string(resizes[0].Body))
	require.Equal(t, "6", state.Attributes["min_nodes"])
	require.Equal(t, "6", state.Attributes["node_count"])
}

// A change of backup_retention_days alone goes only to the state, so the
// update calls no API.
func TestUpdateBackupRetentionOnly(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	// The API does not return backup_retention_days, so Read does not set it.
	state.Attributes["backup_retention_days"] = "1"
	callsBefore := len(srv.Calls())

	config := standardConfig()
	config["backup_retention_days"] = 14
	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	require.Len(t, srv.Calls(), callsBefore, "the update must not call the API")
	require.Equal(t, "14", state.Attributes["backup_retention_days"])
}

// A cluster that already has min_nodes nodes, for example after a resize
// outside Terraform, gets no resize.
func TestUpdateMinNodesAlreadyResized(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	resized := scyllatest.Cluster(3)
	resized.Nodes = scyllatest.Nodes(3, 6)
	srv.ServeCluster(resized)

	config := standardConfig()
	config["min_nodes"] = 6
	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	require.Empty(t, srv.CallsTo(http.MethodPost, clusterPath+"/resize"))
	require.Equal(t, "6", state.Attributes["node_count"])
}

func TestUpdateMinNodesWaitsForRunningRequest(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	var polls atomic.Int32
	srv.Handle(http.MethodGet, requestsPath, func(r *http.Request, _ []byte) scyllatest.Response {
		if r.URL.Query().Get("type") == "CREATE_CLUSTER" {
			return scyllatest.Response{Data: []model.ClusterRequest{{ID: createRequestID, Status: "COMPLETED"}}}
		}
		if r.URL.Query().Get("type") == "RESIZE_CLUSTER_V3" {
			return scyllatest.Response{Data: []model.ClusterRequest{}}
		}
		if polls.Add(1) == 1 {
			return scyllatest.Response{Data: []model.ClusterRequest{{ID: 20, Status: "IN_PROGRESS"}}}
		}
		return scyllatest.Response{Data: []model.ClusterRequest{}}
	})
	var pollsAtResize atomic.Int32
	srv.Handle(http.MethodPost, clusterPath+"/resize", func(*http.Request, []byte) scyllatest.Response {
		pollsAtResize.Store(polls.Load())
		return scyllatest.Response{Data: model.ClusterRequest{ID: 21, Status: "QUEUED"}}
	})
	srv.ServeRequest(21, 3, "COMPLETED")

	config := standardConfig()
	config["min_nodes"] = 6
	_, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	require.Len(t, srv.CallsTo(http.MethodPost, clusterPath+"/resize"), 1)
	require.Equal(t, int32(2), pollsAtResize.Load(), "the resize must come after the wait")
}

// The API opens a support ticket for each resize that it sends to support. So
// while the newest resize request waits for support, the update does not send
// a resize to the same size. The user cannot close that request, so a resize
// to another size goes through.
func TestUpdateMinNodesWaitsForSupport(t *testing.T) {
	t.Parallel()
	// support is a resize request that the API sent to support. It resizes
	// datacenter 30 to nodes nodes in three racks.
	support := func(nodes int) model.ClusterRequest {
		rack := fmt.Sprintf(`{"instances":[{"amount":%d}]}`, nodes/3)
		return model.ClusterRequest{ID: 10, Status: "NOT_AUTOMATED", RequestBody: `{"topology":{"target":{"datacenters":` +
			`[{"id":30,"racks":[` + rack + `,` + rack + `,` + rack + `]}]}}}`}
	}
	for _, tt := range []struct {
		name       string
		resizes    []model.ClusterRequest
		wantResize bool
	}{
		{
			name:    "the same resize waits for support",
			resizes: []model.ClusterRequest{support(6), {ID: 8, Status: "COMPLETED"}},
		},
		{
			name:       "a resize to another size waits for support",
			resizes:    []model.ClusterRequest{support(9)},
			wantResize: true,
		},
		{
			name:       "a newer resize ended",
			resizes:    []model.ClusterRequest{support(6), {ID: 11, Status: "COMPLETED"}},
			wantResize: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			state := importCluster(t, srv, c, scyllatest.Cluster(3))
			srv.Handle(http.MethodGet, requestsPath, func(r *http.Request, _ []byte) scyllatest.Response {
				switch r.URL.Query().Get("type") {
				case "CREATE_CLUSTER":
					return scyllatest.Response{Data: []model.ClusterRequest{{ID: createRequestID, Status: "COMPLETED"}}}
				case "RESIZE_CLUSTER_V3":
					return scyllatest.Response{Data: tt.resizes}
				}
				return scyllatest.Response{Data: []model.ClusterRequest{}}
			})
			srv.Reply(http.MethodPost, clusterPath+"/resize", model.ClusterRequest{ID: 21, Status: "QUEUED"})
			srv.ServeRequest(21, 3, "COMPLETED")

			config := standardConfig()
			config["min_nodes"] = 6
			state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

			if tt.wantResize {
				require.False(t, diags.HasError(), "%v", diags)
				require.Len(t, srv.CallsTo(http.MethodPost, clusterPath+"/resize"), 1)
				return
			}
			require.True(t, diags.HasError())
			require.Equal(t, "The API sent resize request 10 of cluster 3 to ScyllaDB Cloud support", diags[0].Summary)
			require.Empty(t, srv.CallsTo(http.MethodPost, clusterPath+"/resize"))
			require.Equal(t, "3", state.Attributes["min_nodes"])
		})
	}
}

func TestUpdateScaling(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, xcloudCluster(0.8))
	srv.Handle(http.MethodPut, clusterPath+"/dc/30/scaling", func(*http.Request, []byte) scyllatest.Response {
		srv.ServeCluster(xcloudCluster(0.7))
		return scyllatest.Response{Data: model.ClusterRequest{ID: 22, Status: "QUEUED"}}
	})
	srv.ServeRequest(22, 3, "COMPLETED")

	state, diags := providertest.Apply(t, ResourceCluster(), c, state, xcloudConfig(0.7))

	require.False(t, diags.HasError(), "%v", diags)
	puts := srv.CallsTo(http.MethodPut, clusterPath+"/dc/30/scaling")
	require.Len(t, puts, 1)
	require.Equal(t, *xcloudScaling(0.7), scyllatest.Body[model.Scaling](t, puts[0]))
	require.Equal(t, "0.7", state.Attributes["scaling.0.storage_policy.0.target_utilization"])
}

// A rename must never replace the cluster: the replacement deletes the data.
func TestUpdateNameRenames(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	renamed := scyllatest.Cluster(3)
	renamed.ClusterName = "renamed"
	srv.Handle(http.MethodPatch, clusterPath+"/name", func(*http.Request, []byte) scyllatest.Response {
		srv.ServeCluster(renamed)
		return scyllatest.Response{Data: model.ClusterRequest{ID: 23, Status: "QUEUED"}}
	})
	srv.ServeRequest(23, 3, "COMPLETED")

	config := standardConfig()
	config["name"] = "renamed"
	diff, err := providertest.Plan(t, ResourceCluster(), c, state, config)
	require.NoError(t, err)
	require.False(t, diff.RequiresNew(), "a rename must not replace the cluster")
	require.Equal(t, "cluster-3", diff.Attributes["name"].Old)
	require.Equal(t, "renamed", diff.Attributes["name"].New)

	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	renames := srv.CallsTo(http.MethodPatch, clusterPath+"/name")
	require.Len(t, renames, 1)
	require.JSONEq(t, `{"name":"renamed"}`, string(renames[0].Body))
	require.Empty(t, srv.CallsTo(http.MethodPost, clusterPath+"/delete"))
	require.Equal(t, "renamed", state.Attributes["name"])
}

// Delete sends the name from the state. So when the API surely did not rename
// the cluster, the state keeps the old name. When the API may have accepted
// the rename, the rename can still complete, so the state gets the new name.
func TestUpdateNameFails(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// serve answers the rename and the poll of its request 23.
		serve    func(*scyllatest.Server)
		wantErr  string
		wantName string
	}{
		{
			name: "the API refuses the rename",
			serve: func(srv *scyllatest.Server) {
				srv.Error(http.MethodPatch, clusterPath+"/name", "044005") // Cluster name is already used
			},
			wantErr:  "API error 044005: Cluster name is already used",
			wantName: "cluster-3",
		},
		{
			name: "a general error can come after the API queued the rename",
			serve: func(srv *scyllatest.Server) {
				srv.Error(http.MethodPatch, clusterPath+"/name", "044002")
			},
			wantErr:  "API error 044002: General error renaming the cluster",
			wantName: "renamed",
		},
		{
			name: "the rename request fails",
			serve: func(srv *scyllatest.Server) {
				srv.Reply(http.MethodPatch, clusterPath+"/name", model.ClusterRequest{ID: 23, Status: "QUEUED"})
				srv.ServeRequest(23, 3, "FAILED")
			},
			wantErr:  "cluster request ID 23 failed",
			wantName: "cluster-3",
		},
		{
			name: "the wait for the rename request fails",
			serve: func(srv *scyllatest.Server) {
				srv.Reply(http.MethodPatch, clusterPath+"/name", model.ClusterRequest{ID: 23, Status: "QUEUED"})
				srv.Error(http.MethodGet, "/account/1/cluster/request/23", "041190") // General error getting cluster requests
			},
			wantErr:  "API error 041190: General error getting cluster requests",
			wantName: "renamed",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			state := importCluster(t, srv, c, scyllatest.Cluster(3))
			tt.serve(srv)

			config := standardConfig()
			config["name"] = "renamed"
			state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

			require.True(t, diags.HasError())
			require.Equal(t, `Cannot rename cluster 3 to "renamed"`, diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
			require.Len(t, srv.CallsTo(http.MethodPatch, clusterPath+"/name"), 1)
			require.Equal(t, tt.wantName, state.Attributes["name"])
		})
	}
}

// The cluster can be deleted outside Terraform after the plan. The API then
// answers 040001 for a DELETED cluster and CLUSTER_DELETED for a cluster
// that is PENDING_DELETE. The update must fail with an error that tells
// this, and keep the cluster in the state: an update that returns no
// state makes Terraform fail with "Provider produced inconsistent result".
// The next refresh removes a DELETED cluster from the state.
func TestUpdateClusterDeletedOutside(t *testing.T) {
	t.Parallel()
	renamed := standardConfig()
	renamed["name"] = "renamed"
	resized := standardConfig()
	resized["min_nodes"] = 6
	for _, tt := range []struct {
		name    string
		cluster *model.Cluster
		config  map[string]any
		// path and method answer with code after the plan.
		method, path, code string
		// key keeps the value want in the state. Scaling keeps no value.
		key, want string
	}{
		{
			name:    "rename of a DELETED cluster",
			cluster: scyllatest.Cluster(3),
			config:  renamed,
			method:  http.MethodPatch, path: clusterPath + "/name", code: "040001",
			key: "name", want: "cluster-3",
		},
		{
			name:    "resize of a DELETED cluster",
			cluster: scyllatest.Cluster(3),
			config:  resized,
			method:  http.MethodGet, path: clusterPath, code: "040001",
			key: "min_nodes", want: "3",
		},
		{
			name:    "resize of a PENDING_DELETE cluster",
			cluster: scyllatest.Cluster(3),
			config:  resized,
			method:  http.MethodGet, path: clusterPath, code: "CLUSTER_DELETED",
			key: "min_nodes", want: "3",
		},
		{
			name:    "resize that waits for the requests of a DELETED cluster",
			cluster: scyllatest.Cluster(3),
			config:  resized,
			method:  http.MethodGet, path: requestsPath, code: "040001",
			key: "min_nodes", want: "3",
		},
		{
			name:    "scaling update of a DELETED cluster",
			cluster: xcloudCluster(0.8),
			config:  xcloudConfig(0.7),
			method:  http.MethodGet, path: clusterPath, code: "040001",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			state := importCluster(t, srv, c, tt.cluster)
			diff, err := providertest.Plan(t, ResourceCluster(), c, state, tt.config)
			require.NoError(t, err)
			srv.Error(tt.method, tt.path, tt.code)

			state, diags := ResourceCluster().Apply(context.Background(), state, diff, c)

			require.True(t, diags.HasError(), "%v", diags)
			require.Contains(t, diagText(diags), "Cluster 3 was deleted outside Terraform, or its delete is in progress\n"+
				"Run terraform refresh. The refresh removes a deleted cluster from the state. "+
				"If the delete is in progress, wait until it ends.")
			require.NotNil(t, state)
			require.Equal(t, "3", state.ID)
			if tt.key != "" {
				require.Equal(t, tt.want, state.Attributes[tt.key])
			}
		})
	}
}

// One apply sends each changed field, in the order of clusterUpdateSteps.
func TestUpdateNameAndMinNodes(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	srv.Reply(http.MethodPatch, clusterPath+"/name", model.ClusterRequest{ID: 23, Status: "QUEUED"})
	srv.ServeRequest(23, 3, "COMPLETED")
	srv.Reply(http.MethodPost, clusterPath+"/resize", model.ClusterRequest{ID: 21, Status: "QUEUED"})
	changed := scyllatest.Cluster(3)
	changed.ClusterName = "renamed"
	changed.Nodes = scyllatest.Nodes(3, 6)
	srv.Handle(http.MethodGet, "/account/1/cluster/request/21", func(*http.Request, []byte) scyllatest.Response {
		srv.ServeCluster(changed)
		return scyllatest.Response{Data: model.ClusterRequest{ID: 21, ClusterID: 3, Status: "COMPLETED"}}
	})

	config := standardConfig()
	config["name"] = "renamed"
	config["min_nodes"] = 6
	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	var writes []string
	for _, call := range srv.Calls() {
		if call.Method != http.MethodGet {
			writes = append(writes, call.Method+" "+call.Path)
		}
	}
	require.Equal(t, []string{"PATCH " + clusterPath + "/name", "POST " + clusterPath + "/resize"}, writes)
	require.Equal(t, "renamed", state.Attributes["name"])
	require.Equal(t, "6", state.Attributes["min_nodes"])
}

// When the rename fails, the update does not resize, and the state keeps the
// old min_nodes, so that the next plan sends the resize.
func TestUpdateNameFailsBeforeMinNodes(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	srv.Error(http.MethodPatch, clusterPath+"/name", "044005") // Cluster name is already used

	config := standardConfig()
	config["name"] = "renamed"
	config["min_nodes"] = 6
	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.True(t, diags.HasError())
	require.Empty(t, srv.CallsTo(http.MethodPost, clusterPath+"/resize"))
	require.Equal(t, "cluster-3", state.Attributes["name"])
	require.Equal(t, "3", state.Attributes["min_nodes"])
}

func TestDeleteCluster(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		reply   scyllatest.Response
		wantErr string
	}{
		{name: "already deleted", reply: scyllatest.Response{Error: "040001"}},
		{name: "API error", reply: scyllatest.Response{Error: "040802"}, wantErr: "API error 040802: General error deleting the cluster"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Reply(http.MethodGet, clusterPath+"/request", []model.ClusterRequest{})
			srv.Sequence(http.MethodPost, clusterPath+"/delete", tt.reply)
			state := providertest.State("3", map[string]string{"name": "cluster-3", "backup_retention_days": "7"})

			diags := providertest.Destroy(t, ResourceCluster(), srv.Client(t), state)

			deletes := srv.CallsTo(http.MethodPost, clusterPath+"/delete")
			require.Len(t, deletes, 1)
			require.JSONEq(t, `{"clusterName":"cluster-3","backupRetentionDays":7}`, string(deletes[0].Body))
			if tt.wantErr == "" {
				require.False(t, diags.HasError(), "%v", diags)
				return
			}
			require.True(t, diags.HasError())
			require.Equal(t, "Cannot delete cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
		})
	}
}

// The API only queues a delete. Destroy waits until the delete request ends,
// so that the cluster is gone when destroy returns.
func TestDeleteClusterWaits(t *testing.T) {
	t.Parallel()
	const requestPath = "/account/1/cluster/request/30"
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, clusterPath+"/request", []model.ClusterRequest{})
	srv.Reply(http.MethodPost, clusterPath+"/delete", model.ClusterRequest{ID: 30, Status: "QUEUED"})
	srv.Sequence(http.MethodGet, requestPath,
		scyllatest.Response{Data: model.ClusterRequest{ID: 30, Status: "IN_PROGRESS"}},
		scyllatest.Response{Data: model.ClusterRequest{ID: 30, Status: "COMPLETED"}},
	)
	state := providertest.State("3", map[string]string{"name": "cluster-3"})

	diags := providertest.Destroy(t, ResourceCluster(), srv.Client(t), state)

	require.False(t, diags.HasError(), "%v", diags)
	require.Len(t, srv.CallsTo(http.MethodGet, requestPath), 2)
}
