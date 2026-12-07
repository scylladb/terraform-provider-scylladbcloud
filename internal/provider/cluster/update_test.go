package cluster

import (
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const (
	fakeClusterPath = "/account/1/cluster/42"
	fakeDCID        = 5
)

// fakeCluster is cluster 42 in the fake API: AWS, us-east-1, one datacenter.
// A resize or a scaling update changes it, and Read gets it back.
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
		EncryptionAtRest:  &model.EncryptionAtRest{Provider: "scylla-aws", KeyID: "key-deadbeef"},
		Datacenter:        &dc,
		Datacenters:       []model.Datacenter{dc},
		Nodes:             nodes,
	}
}

// serve adds the routes of Read, Update and Delete. Request 1 created the
// cluster. A resize or a scaling update is request 2.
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

	queued := scyllatest.Response{Data: model.ClusterRequest{ID: 2, Status: "QUEUED"}}
	srv.Handle(http.MethodPost, fakeClusterPath+"/resize", func(_ *http.Request, body []byte) scyllatest.Response {
		var req struct {
			DCNodes []struct {
				WantedSize int `json:"wantedSize"`
			} `json:"dcNodes"`
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.DCNodes) != 1 {
			return scyllatest.Response{Status: http.StatusBadRequest, Error: "BAD_BODY"}
		}
		f.mu.Lock()
		f.nodes = req.DCNodes[0].WantedSize
		f.mu.Unlock()
		return queued
	})
	srv.Handle(http.MethodPut, fakeClusterPath+"/dc/5/scaling", func(_ *http.Request, body []byte) scyllatest.Response {
		var s model.Scaling
		if err := json.Unmarshal(body, &s); err != nil {
			return scyllatest.Response{Status: http.StatusBadRequest, Error: "BAD_BODY"}
		}
		f.mu.Lock()
		f.scaling = &s
		f.mu.Unlock()
		return queued
	})
	srv.Reply(http.MethodPost, fakeClusterPath+"/delete", model.ClusterRequest{ID: 3, Status: "QUEUED"})
}

func fakeClient(t testing.TB, srv *scyllatest.Server) *scylla.Client {
	t.Helper()
	c := srv.Client(t)
	c.Meta = &scylla.Cloudmeta{CloudProviders: []scylla.CloudProvider{{
		CloudProvider:        &model.CloudProvider{ID: 1, Name: "AWS"},
		CloudProviderRegions: &model.CloudProviderRegions{Regions: []model.CloudProviderRegion{{ID: 1, ExternalID: "us-east-1"}}},
	}}}
	return c
}

// clusterFixture returns a fixture whose fake API has a cluster with nodes
// nodes and the X Cloud scaling of scaling, if it is not nil.
func clusterFixture(name string, nodes int, scaling *model.Scaling, state func() *terraform.InstanceState, config map[string]cty.Value) providertest.Fixture {
	return providertest.Fixture{
		Name:   name,
		State:  state,
		Config: config,
		Serve: func(t testing.TB) (any, *scyllatest.Server) {
			srv := scyllatest.New(t)
			f := &fakeCluster{nodes: nodes, scaling: scaling}
			f.serve(srv)
			return fakeClient(t, srv), srv
		},
		Values: map[string][2]cty.Value{
			// min_nodes must be a multiple of replication_factor.
			"min_nodes":          {cty.NumberIntVal(9), cty.NumberIntVal(12)},
			"replication_factor": {cty.NumberIntVal(2), cty.NumberIntVal(6)},
			"scaling.instance_families": {
				cty.ListVal([]cty.Value{cty.StringVal("i3"), cty.StringVal("i4i")}),
				cty.ListVal([]cty.Value{cty.StringVal("i4i")}),
			},
			"scaling.instance_types": {
				cty.ListVal([]cty.Value{cty.StringVal("i4i.large"), cty.StringVal("i4i.xlarge")}),
				cty.ListVal([]cty.Value{cty.StringVal("i4i.xlarge")}),
			},
		},
		DeleteOnly: []string{"backup_retention_days"},
	}
}

func TestUpdateCluster(t *testing.T) {
	t.Parallel()

	standard := existingClusterConfig(6)
	standard["replication_factor"] = cty.NumberIntVal(3)
	standard["backup_retention_days"] = cty.NumberIntVal(1)

	families := scalingValues{families: []string{"i3"}, minGB: 500, target: 0.75, vcpuMin: 8}
	types := scalingValues{types: []string{"i4i.large"}, minGB: 500, target: 0.75, vcpuMin: 8}

	providertest.CheckInPlaceFields(t, "scylladbcloud_cluster", ResourceCluster(),
		clusterFixture("standard", 6, nil, func() *terraform.InstanceState {
			return existingClusterState("3", "6")
		}, standard),
		clusterFixture("families", 3, families.api(), families.clusterState, families.clusterConfig()),
		clusterFixture("types", 3, types.api(), types.clusterState, types.clusterConfig()),
	)
}

// scalingValues is a scaling block with both policies. Either families or
// types is set.
type scalingValues struct {
	families, types []string
	minGB, vcpuMin  int64
	target          float64
}

// clusterState is the state of an X Cloud cluster with the scaling block of v.
func (v scalingValues) clusterState() *terraform.InstanceState {
	state := existingClusterState("3", "0")
	for _, k := range []string{"node_type", "min_nodes", "node_disk_size"} {
		delete(state.Attributes, k)
	}
	maps.Copy(state.Attributes, map[string]string{
		"scaling.#":                                     "1",
		"scaling.0.instance_families.#":                 strconv.Itoa(len(v.families)),
		"scaling.0.instance_types.#":                    strconv.Itoa(len(v.types)),
		"scaling.0.storage_policy.#":                    "1",
		"scaling.0.storage_policy.0.min_gb":             strconv.FormatInt(v.minGB, 10),
		"scaling.0.storage_policy.0.target_utilization": strconv.FormatFloat(v.target, 'g', -1, 64),
		"scaling.0.vcpu_policy.#":                       "1",
		"scaling.0.vcpu_policy.0.min":                   strconv.FormatInt(v.vcpuMin, 10),
	})
	for i, f := range v.families {
		state.Attributes["scaling.0.instance_families."+strconv.Itoa(i)] = f
	}
	for i, typ := range v.types {
		state.Attributes["scaling.0.instance_types."+strconv.Itoa(i)] = typ
	}
	return state
}

// clusterConfig is the config of the cluster of clusterState.
func (v scalingValues) clusterConfig() map[string]cty.Value {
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
	return map[string]cty.Value{
		"name":   cty.StringVal("cluster"),
		"cloud":  cty.StringVal("AWS"),
		"region": cty.StringVal("us-east-1"),
		"scaling": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
			"instance_families": list(v.families),
			"instance_types":    list(v.types),
			"storage_policy": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
				"min_gb":             cty.NumberIntVal(v.minGB),
				"target_utilization": cty.NumberFloatVal(v.target),
			})}),
			"vcpu_policy": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
				"min": cty.NumberIntVal(v.vcpuMin),
			})}),
		})}),
	}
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
