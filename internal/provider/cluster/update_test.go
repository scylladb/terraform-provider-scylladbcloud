package cluster

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/resourcetest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// The tests in this file drive the plan and the apply of the SDK against a
// fake API. Each one changes one in-place field and checks the request that
// Update sends.

const (
	fakeClusterPath = "/account/1/cluster/42"
	fakeDCID        = 5
)

// fakeCluster is cluster 42 in the fake API: AWS, us-east-1, one datacenter.
// Read gets it back with the changes that the test makes.
type fakeCluster struct {
	mu      sync.Mutex
	nodes   int
	scaling *model.Scaling
}

func (f *fakeCluster) get() model.Cluster {
	f.mu.Lock()
	defer f.mu.Unlock()
	nodes := make([]model.Node, f.nodes)
	for i := range nodes {
		nodes[i] = model.Node{ID: int64(i + 1), Status: "ACTIVE"}
	}
	dc := model.Datacenter{ID: fakeDCID, Name: "AWS_US_EAST_1", CIDRBlock: "172.31.0.0/16", Scaling: f.scaling}
	if f.scaling == nil {
		dc.InstanceID = 10
	}
	return model.Cluster{
		ID:                42,
		ClusterName:       "cluster",
		CloudProviderID:   1,
		UserAPIInterface:  "CQL",
		ReplicationFactor: 3,
		DNS:               true,
		Region:            &model.CloudProviderRegion{ID: 1, ExternalID: "us-east-1"},
		ScyllaVersion:     &model.ScyllaVersion{Version: "2025.1"},
		Instance:          &model.CloudProviderInstance{TotalStorage: 468},
		EncryptionAtRest:  &model.EncryptionAtRest{Provider: "scylla-aws", KeyID: "key-deadbeef"},
		Datacenter:        &dc,
		Datacenters:       []model.Datacenter{dc},
		Nodes:             nodes,
	}
}

// serve adds the routes of Read and of the wait for cluster requests.
// Request 1 created the cluster. Each test sends its own request 2.
func (f *fakeCluster) serve(srv *scyllatest.Server) {
	srv.Handle(http.MethodGet, fakeClusterPath, func(*http.Request, []byte) scyllatest.Response {
		return scyllatest.Response{Data: map[string]any{"cluster": f.get()}}
	})
	srv.Handle(http.MethodGet, fakeClusterPath+"/dc/5", func(*http.Request, []byte) scyllatest.Response {
		return scyllatest.Response{Data: f.get().Datacenters[0]}
	})
	srv.Handle(http.MethodGet, fakeClusterPath+"/request", func(r *http.Request, _ []byte) scyllatest.Response {
		if r.URL.Query().Get("type") == "CREATE_CLUSTER" {
			return scyllatest.Response{Data: []model.ClusterRequest{{ID: 1, Status: "COMPLETED"}}}
		}
		return scyllatest.Response{Data: []model.ClusterRequest{}}
	})
	srv.Reply(http.MethodGet, "/account/1/cluster/request/2", model.ClusterRequest{ID: 2, Status: "COMPLETED"})
	srv.Reply(http.MethodGet, "/deployment/cloud-provider/1/region/1", model.CloudProviderInstances{
		Instances: []model.CloudProviderInstance{
			{ID: 10, ExternalID: "i3.large", Family: "i3", TotalStorage: 468},
			{ID: 11, ExternalID: "i4i.large", Family: "i4i", TotalStorage: 468},
			{ID: 12, ExternalID: "i4i.xlarge", Family: "i4i", TotalStorage: 937},
		},
	})
	srv.Fail(http.MethodGet, fakeClusterPath+"/certificate", http.StatusBadRequest, "041201")
}

func fakeClient(t *testing.T, srv *scyllatest.Server) *scylla.Client {
	t.Helper()
	c := srv.Client(t)
	c.Meta = &scylla.Cloudmeta{CloudProviders: []scylla.CloudProvider{{
		CloudProvider:        &model.CloudProvider{ID: 1, Name: "AWS"},
		CloudProviderRegions: &model.CloudProviderRegions{Regions: []model.CloudProviderRegion{{ID: 1, ExternalID: "us-east-1"}}},
	}}}
	return c
}

// applyChange plans config against state and applies the plan. The plan must
// update the cluster in place.
func applyChange(t *testing.T, c *scylla.Client, state *terraform.InstanceState, config map[string]cty.Value) *terraform.InstanceState {
	t.Helper()
	diff, err := clusterDiff(t, state, config)
	require.NoError(t, err)
	return resourcetest.ApplyInPlace(t, ResourceCluster(), state, diff, c)
}

func TestUpdateMinNodes(t *testing.T) {
	t.Parallel()

	srv := scyllatest.New(t)
	f := &fakeCluster{nodes: 3}
	f.serve(srv)
	srv.Handle(http.MethodPost, fakeClusterPath+"/resize", func(*http.Request, []byte) scyllatest.Response {
		f.mu.Lock()
		f.nodes = 6
		f.mu.Unlock()
		return scyllatest.Response{Data: model.ClusterRequest{ID: 2, Status: "QUEUED"}}
	})

	newState := applyChange(t, fakeClient(t, srv), existingClusterState("3", "3"), standardConfig(6))

	calls := srv.CallsTo(http.MethodPost, fakeClusterPath+"/resize")
	require.Len(t, calls, 1)
	require.JSONEq(t, `{"dcNodes":[{"dcId":5,"wantedSize":6,"instanceTypeId":10}]}`, string(calls[0].Body))
	require.Equal(t, "6", newState.Attributes["min_nodes"])
	require.Equal(t, "6", newState.Attributes["node_count"])
}

// scalingValues is a scaling block with both policies. Either families or
// types is set.
type scalingValues struct {
	families, types []string
	minGB, vcpuMin  int64
	target          float64
}

func (v scalingValues) state() map[string]string {
	attrs := map[string]string{
		"scaling.#":                                     "1",
		"scaling.0.instance_families.#":                 strconv.Itoa(len(v.families)),
		"scaling.0.instance_types.#":                    strconv.Itoa(len(v.types)),
		"scaling.0.storage_policy.#":                    "1",
		"scaling.0.storage_policy.0.min_gb":             strconv.FormatInt(v.minGB, 10),
		"scaling.0.storage_policy.0.target_utilization": strconv.FormatFloat(v.target, 'g', -1, 64),
		"scaling.0.vcpu_policy.#":                       "1",
		"scaling.0.vcpu_policy.0.min":                   strconv.FormatInt(v.vcpuMin, 10),
	}
	for i, f := range v.families {
		attrs["scaling.0.instance_families."+strconv.Itoa(i)] = f
	}
	for i, typ := range v.types {
		attrs["scaling.0.instance_types."+strconv.Itoa(i)] = typ
	}
	return attrs
}

func (v scalingValues) config() cty.Value {
	list := func(values []string) cty.Value {
		if len(values) == 0 {
			return cty.NullVal(cty.List(cty.String))
		}
		var out []cty.Value
		for _, s := range values {
			out = append(out, cty.StringVal(s))
		}
		return cty.ListVal(out)
	}
	return cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
		"instance_families": list(v.families),
		"instance_types":    list(v.types),
		"storage_policy": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
			"min_gb":             cty.NumberIntVal(v.minGB),
			"target_utilization": cty.NumberFloatVal(v.target),
		})}),
		"vcpu_policy": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
			"min": cty.NumberIntVal(v.vcpuMin),
		})}),
	})})
}

// api returns the block as the API has it, with the instance IDs of
// fakeCluster.
func (v scalingValues) api() *model.Scaling {
	ids := map[string]int64{"i4i.large": 11, "i4i.xlarge": 12}
	s := &model.Scaling{
		Mode:             model.ScalingXCloud,
		InstanceFamilies: v.families,
		Policies: &model.ScalingPolicies{
			Storage: &model.ScalingStoragePolicy{Min: v.minGB, TargetUtilization: v.target},
			VCPU:    &model.ScalingVCPUPolicy{Min: v.vcpuMin},
		},
	}
	for _, typ := range v.types {
		s.InstanceTypeIDs = append(s.InstanceTypeIDs, ids[typ])
	}
	return s
}

func TestUpdateScaling(t *testing.T) {
	t.Parallel()

	families := scalingValues{families: []string{"i3"}, minGB: 500, target: 0.75, vcpuMin: 8}
	types := scalingValues{types: []string{"i4i.large"}, minGB: 500, target: 0.75, vcpuMin: 8}
	tests := []struct {
		name     string
		old, new scalingValues
	}{
		{name: "policies", old: families, new: scalingValues{families: []string{"i3"}, minGB: 400, target: 0.8, vcpuMin: 7}},
		{name: "instance_families", old: families, new: scalingValues{families: []string{"i4i"}, minGB: 500, target: 0.75, vcpuMin: 8}},
		{name: "instance_types", old: types, new: scalingValues{types: []string{"i4i.large", "i4i.xlarge"}, minGB: 500, target: 0.75, vcpuMin: 8}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := scyllatest.New(t)
			f := &fakeCluster{nodes: 3, scaling: tt.old.api()}
			f.serve(srv)
			srv.Handle(http.MethodPut, fakeClusterPath+"/dc/5/scaling", func(_ *http.Request, body []byte) scyllatest.Response {
				var s model.Scaling
				if err := json.Unmarshal(body, &s); err != nil {
					return scyllatest.Response{Status: http.StatusBadRequest, Error: "BAD_BODY"}
				}
				f.mu.Lock()
				f.scaling = &s
				f.mu.Unlock()
				return scyllatest.Response{Data: model.ClusterRequest{ID: 2, Status: "QUEUED"}}
			})

			state := existingClusterState("3", "0")
			for _, k := range []string{"node_type", "min_nodes", "node_disk_size"} {
				delete(state.Attributes, k)
			}
			maps.Copy(state.Attributes, tt.old.state())
			config := map[string]cty.Value{
				"name":    cty.StringVal("cluster"),
				"cloud":   cty.StringVal("AWS"),
				"region":  cty.StringVal("us-east-1"),
				"scaling": tt.new.config(),
			}

			newState := applyChange(t, fakeClient(t, srv), state, config)

			calls := srv.CallsTo(http.MethodPut, fakeClusterPath+"/dc/5/scaling")
			require.Len(t, calls, 1)
			want, err := json.Marshal(tt.new.api())
			require.NoError(t, err)
			require.JSONEq(t, string(want), string(calls[0].Body))
			for k, v := range tt.new.state() {
				require.Equal(t, v, newState.Attributes[k], k)
			}
		})
	}
}

// TestUpdateBackupRetentionDays checks that the new value reaches the API when
// the cluster is deleted. The API has the value only in the delete request, so
// Update must not send a request.
func TestUpdateBackupRetentionDays(t *testing.T) {
	t.Parallel()

	srv := scyllatest.New(t)
	c := fakeClient(t, srv)
	config := standardConfig(3)
	config["backup_retention_days"] = cty.NumberIntVal(5)

	newState := applyChange(t, c, existingClusterState("3", "3"), config)
	require.Empty(t, srv.Calls(), "Update sent a request")
	require.Equal(t, "5", newState.Attributes["backup_retention_days"])

	srv.Reply(http.MethodPost, fakeClusterPath+"/delete", model.ClusterRequest{ID: 2, Status: "QUEUED"})
	_, diags := ResourceCluster().Apply(context.Background(), newState, &terraform.InstanceDiff{Destroy: true}, c)
	require.False(t, diags.HasError(), "%v", diags)

	calls := srv.CallsTo(http.MethodPost, fakeClusterPath+"/delete")
	require.Len(t, calls, 1)
	require.JSONEq(t, `{"clusterName":"cluster","backupRetentionDays":5}`, string(calls[0].Body))
}
