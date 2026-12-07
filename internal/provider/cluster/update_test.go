package cluster

import (
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateCluster(t *testing.T) {
	t.Parallel()

	standard := scyllatest.Cluster(3)
	standard.Nodes = scyllatest.Nodes(3, 6)
	standardCfg := standardConfig()
	standardCfg["min_nodes"] = 6
	standardCfg["replication_factor"] = 3
	standardCfg["backup_retention_days"] = 1

	families := xcloudCluster(0.75)
	families.Datacenter.Scaling.Policies.VCPU = &model.ScalingVCPUPolicy{Min: 8}
	familiesCfg := xcloudConfig(0.75)
	familiesCfg["scaling"].([]any)[0].(map[string]any)["vcpu_policy"] = []any{map[string]any{"min": 8}}

	types := xcloudCluster(0.75)
	types.Datacenter.Scaling.InstanceFamilies = nil
	types.Datacenter.Scaling.InstanceTypeIDs = []int64{scyllatest.InstanceID}
	typesCfg := xcloudConfig(0.75)
	typesScaling := typesCfg["scaling"].([]any)[0].(map[string]any)
	delete(typesScaling, "instance_families")
	typesScaling["instance_types"] = []any{scyllatest.InstanceType}

	providertest.CheckInPlaceFields(t, "scylladbcloud_cluster", ResourceCluster(),
		clusterFixture("standard", standard, standardCfg),
		clusterFixture("families", families, familiesCfg),
		clusterFixture("types", types, typesCfg),
	)
}

// clusterFixture returns a fixture whose fake API has cl and its config.
func clusterFixture(name string, cl *model.Cluster, config map[string]any) providertest.Fixture {
	return providertest.Fixture{
		Name:   name,
		Config: config,
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			state := importCluster(t, srv, c, cl)
			serveChanges(srv, cl)
			return c, srv, state
		},
		Values: map[string][2]any{
			// min_nodes must be a multiple of replication_factor.
			"min_nodes":                 {9, 12},
			"replication_factor":        {2, 6},
			"scaling.instance_families": {[]any{"i4i", "i3"}, []any{"i3"}},
			"scaling.instance_types":    {[]any{scyllatest.InstanceType, scyllatest.LargeInstance}, []any{scyllatest.LargeInstance}},
		},
		DeleteOnly: []string{"backup_retention_days"},
	}
}

// serveChanges answers a resize, a scaling update and a delete of cl. After a
// resize or a scaling update, the fake API has the changed cluster.
func serveChanges(srv *scyllatest.Server, cl *model.Cluster) {
	var mu sync.Mutex
	current := *cl
	change := func(f func(c *model.Cluster)) scyllatest.Response {
		mu.Lock()
		defer mu.Unlock()
		dc := *current.Datacenter
		current.Datacenter = &dc
		f(&current)
		current.Datacenters = []model.Datacenter{dc}
		changed := current
		srv.ServeCluster(&changed)
		return scyllatest.Response{Data: model.ClusterRequest{ID: 21, Status: "QUEUED"}}
	}
	bad := scyllatest.Response{Status: http.StatusBadRequest, Error: "BAD_BODY"}

	srv.Handle(http.MethodPost, clusterPath+"/resize", func(_ *http.Request, body []byte) scyllatest.Response {
		var req struct {
			DCNodes []struct {
				WantedSize int `json:"wantedSize"`
			} `json:"dcNodes"`
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.DCNodes) != 1 {
			return bad
		}
		return change(func(c *model.Cluster) { c.Nodes = scyllatest.Nodes(c.ID, req.DCNodes[0].WantedSize) })
	})
	srv.Handle(http.MethodPut, clusterPath+"/dc/30/scaling", func(_ *http.Request, body []byte) scyllatest.Response {
		var s model.Scaling
		if err := json.Unmarshal(body, &s); err != nil {
			return bad
		}
		return change(func(c *model.Cluster) { c.Datacenter.Scaling = &s })
	})
	// A second instance family, so that instance_families can change.
	srv.Reply(http.MethodGet, "/deployment/cloud-provider/1/region/1", model.CloudProviderInstances{
		Instances: append(slices.Clone(scyllatest.Instances), model.CloudProviderInstance{
			ID: 12, ExternalID: "i3.large", CloudProviderID: scyllatest.AWSProviderID, TotalStorage: 475, Family: "i3",
		}),
	})
	srv.ServeRequest(21, 3, "COMPLETED")
	srv.Reply(http.MethodPost, clusterPath+"/delete", model.ClusterRequest{ID: 22, Status: "QUEUED"})
}
