package vectorsearch

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// Cluster 3 of scyllatest has datacenter 30, AWS_US_EAST_1.
const (
	vectorSearchPath = "/account/1/cluster/3/dc/30/vector-search"
	instancesPath    = "/deployment/cloud-provider/1/region/1"
	requestID        = 80

	smallID   int64 = 204
	smallType       = "r7g.large"
	largeID   int64 = 205
	largeType       = "r7g.xlarge"
)

func vectorSearchConfig() map[string]any {
	return map[string]any{
		"cluster_id": 3,
		"datacenter": "AWS_US_EAST_1",
		"node_count": 2,
		"node_type":  smallType,
	}
}

func vectorSearchState() *terraform.InstanceState {
	return providertest.State("3/AWS_US_EAST_1", map[string]string{
		"cluster_id":    "3",
		"datacenter":    "AWS_US_EAST_1",
		"datacenter_id": "30",
		"node_count":    "2",
		"node_type":     smallType,
	})
}

// nodes returns the vector search nodes of one rack: count ACTIVE nodes of
// the instance type instanceTypeID and one DELETED node.
func nodes(count int, instanceTypeID int64) model.VectorSearch {
	zone := model.VectorSearchZoneInfo{AZID: "use1-az1", RackName: "RACK0", Nodes: []model.VectorSearchNode{
		{ID: 1, InstanceTypeID: instanceTypeID, Status: "DELETED"},
	}}
	for i := range count {
		zone.Nodes = append(zone.Nodes, model.VectorSearchNode{ID: int64(10 + i), InstanceTypeID: instanceTypeID, Status: "ACTIVE"})
	}
	return model.VectorSearch{Status: "HEALTHY", AvailabilityZones: []model.VectorSearchZoneInfo{zone}}
}

// start returns a fake API with cluster 3 and the vector search instance
// types. An install or a resize changes the nodes, and its request
// completes.
func start(t *testing.T) (*scyllatest.Server, *scylla.Client) {
	t.Helper()
	srv := scyllatest.New(t)
	srv.ServeDatacenters(3)
	srv.Reply(http.MethodGet, instancesPath, model.CloudProviderInstances{Instances: []model.CloudProviderInstance{
		{ID: smallID, ExternalID: smallType},
		{ID: largeID, ExternalID: largeType},
		{ID: 206, ExternalID: "r7g.2xlarge"},
	}})
	srv.Handle(http.MethodPost, vectorSearchPath, change(t, srv))
	srv.Handle(http.MethodPatch, vectorSearchPath, change(t, srv))
	srv.ServeRequest(requestID, 3, "COMPLETED")
	return srv, srv.Client(t)
}

// change answers an install or a resize: the nodes change as the body asks.
func change(t *testing.T, srv *scyllatest.Server) scyllatest.Handler {
	return func(_ *http.Request, body []byte) scyllatest.Response {
		var req model.VectorSearchRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode the body: %v", err)
			return scyllatest.Response{Status: http.StatusBadRequest}
		}
		srv.Reply(http.MethodGet, vectorSearchPath, nodes(req.NodeCount, req.InstanceTypeID))
		return scyllatest.Response{Status: http.StatusAccepted, Data: model.ClusterRequest{ID: requestID, Status: "QUEUED"}}
	}
}

// A create that the API refuses because the datacenter already has vector
// search must not delete it: the nodes can belong to another resource, or to
// an install that is still queued.
func TestCreateVectorSearchRefused(t *testing.T) {
	t.Parallel()

	for code, want := range map[string]string{
		"046102": `"terraform import" and the ID 3/AWS_US_EAST_1`,
		"046115": "Wait until it completes",
	} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			srv, c := start(t)
			srv.Error(http.MethodPost, vectorSearchPath, code)

			state, diags := providertest.Apply(t, ResourceVectorSearch(), c, nil, vectorSearchConfig())

			require.True(t, diags.HasError())
			require.Contains(t, diags[0].Detail, want)
			require.Nil(t, state)
			require.Empty(t, srv.CallsTo(http.MethodDelete, vectorSearchPath))
		})
	}
}

// The plan finds a datacenter or a node type that the API does not have,
// before the apply.
func TestPlanErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		state *terraform.InstanceState
		key   string
		value string
		want  string
	}{
		{
			name:  "unknown datacenter",
			key:   "datacenter",
			value: "GCP_US_CENTRAL_1",
			want:  `unknown datacenter "GCP_US_CENTRAL_1" for cluster 3, expected one of: AWS_US_EAST_1`,
		},
		{
			name:  "unknown node type",
			key:   "node_type",
			value: "i4i.large",
			want:  `unknown vector search node type "i4i.large" for datacenter AWS_US_EAST_1, expected one of: r7g.large, r7g.xlarge, r7g.2xlarge`,
		},
		{
			name:  "unknown new node type",
			state: vectorSearchState(),
			key:   "node_type",
			value: "i4i.large",
			want:  `unknown vector search node type "i4i.large"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, c := start(t)
			config := vectorSearchConfig()
			config[tt.key] = tt.value

			_, err := providertest.Plan(t, ResourceVectorSearch(), c, tt.state, config)

			require.ErrorContains(t, err, tt.want)
		})
	}
}

// A refresh removes the resource from the state only when the nodes are
// gone. The acceptance test cannot make these API states.
func TestReadVectorSearch(t *testing.T) {
	t.Parallel()

	// A case without wantErr expects that the resource is gone.
	tests := []struct {
		name    string
		serve   func(*scyllatest.Server)
		wantErr string
	}{
		{
			name: "only deleted nodes",
			serve: func(srv *scyllatest.Server) {
				srv.Reply(http.MethodGet, vectorSearchPath, nodes(0, smallID))
				serveFlag(srv, false)
			},
		},
		{
			name:  "cluster deleted",
			serve: func(srv *scyllatest.Server) { srv.Error(http.MethodGet, vectorSearchPath, "040001") },
		},
		{
			name:  "datacenter not found",
			serve: func(srv *scyllatest.Server) { srv.Error(http.MethodGet, vectorSearchPath, "0420004") },
		},
		{
			name:    "other error",
			serve:   func(srv *scyllatest.Server) { srv.Error(http.MethodGet, vectorSearchPath, "046301") },
			wantErr: "046301",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, c := start(t)
			tt.serve(srv)

			state, diags := providertest.Read(t, ResourceVectorSearch(), c, vectorSearchState())

			if tt.wantErr != "" {
				require.True(t, diags.HasError())
				require.Contains(t, diags[0].Detail, tt.wantErr)
				return
			}
			require.False(t, diags.HasError(), "%v", diags)
			require.Nil(t, state)
		})
	}
}

// serveFlag answers the cluster details of cluster 3 with the vector search
// flag of its datacenter. The cluster also has a second datacenter, because
// the read of the flag must accept a cluster with more than one.
func serveFlag(srv *scyllatest.Server, enabled bool) {
	srv.Reply(http.MethodGet, "/account/1/cluster/3", map[string]any{"cluster": map[string]any{"dataCenters": []any{
		map[string]any{"id": 31, "vectorSearch": map[string]any{"enabled": !enabled}},
		map[string]any{"id": 30, "vectorSearch": map[string]any{"enabled": enabled}},
	}}})
}

// After a failed install or delete, the datacenter has no node but has the
// vector search flag, and only a delete clears it. The resource stays in the
// state, and the plan replaces it, so that the destroy clears the flag. While
// a change is in progress, the nodes can still come, so the plan fails. When
// a change completes after the refresh, the plan must not replace the new
// nodes.
func TestEmptyWithFlag(t *testing.T) {
	t.Parallel()

	srv, c := start(t)
	srv.Reply(http.MethodGet, vectorSearchPath, nodes(0, smallID))
	serveFlag(srv, true)
	requestsPath := "/account/1/cluster/3/request"
	srv.Reply(http.MethodGet, requestsPath, []model.ClusterRequest{})

	state, diags := providertest.Read(t, ResourceVectorSearch(), c, vectorSearchState())
	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "0", state.Attributes["node_count"])

	diff, err := providertest.Plan(t, ResourceVectorSearch(), c, state, vectorSearchConfig())
	require.NoError(t, err)
	require.True(t, diff.RequiresNew())

	srv.Reply(http.MethodGet, requestsPath, []model.ClusterRequest{{ID: requestID, RequestType: "INSTALL_VECTOR_SEARCH", Status: "QUEUED"}})
	_, err = providertest.Plan(t, ResourceVectorSearch(), c, state, vectorSearchConfig())
	require.ErrorContains(t, err, "is in progress")

	// A new cluster_id already replaces the resource, so the plan does not
	// read the old datacenter in the new cluster.
	srv.ServeDatacenters(4)
	otherCluster := vectorSearchConfig()
	otherCluster["cluster_id"] = 4
	diff, err = providertest.Plan(t, ResourceVectorSearch(), c, state, otherCluster)
	require.NoError(t, err)
	require.True(t, diff.RequiresNew())

	srv.Reply(http.MethodGet, requestsPath, []model.ClusterRequest{})
	srv.Reply(http.MethodGet, vectorSearchPath, nodes(2, smallID))
	diff, err = providertest.Plan(t, ResourceVectorSearch(), c, state, vectorSearchConfig())
	require.NoError(t, err)
	require.False(t, diff.RequiresNew())
}

// After a failed resize, the nodes have two types. Each refresh must show a
// node_type that differs from the configured type, so that each plan
// changes all nodes to it.
func TestReadVectorSearchMixedTypes(t *testing.T) {
	t.Parallel()
	srv, c := start(t)
	vs := nodes(2, smallID)
	vs.AvailabilityZones[0].Nodes[1].InstanceTypeID = largeID
	srv.Reply(http.MethodGet, vectorSearchPath, vs)

	state := vectorSearchState()
	for range 2 {
		var diags diag.Diagnostics
		state, diags = providertest.Read(t, ResourceVectorSearch(), c, state)

		require.False(t, diags.HasError(), "%v", diags)
		require.Equal(t, smallType+", "+largeType, state.Attributes["node_type"])
	}
}

// A destroy succeeds when a delete of the cluster or the datacenter
// already removed the nodes.
func TestDeleteVectorSearchGone(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"040001", "0420004"} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			srv, c := start(t)
			srv.Error(http.MethodDelete, vectorSearchPath, code)

			diags := providertest.Destroy(t, ResourceVectorSearch(), c, vectorSearchState())

			require.False(t, diags.HasError(), "%v", diags)
		})
	}
}
