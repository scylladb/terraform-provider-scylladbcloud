package cluster

import (
	"encoding/json"
	"net/http"
	"slices"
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
	standardCfg["client_encryption_mode"] = encryptionModeOptional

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
			// The API does not return backup_retention_days, so Read does
			// not set it. The config has the default, 1.
			state.Attributes["backup_retention_days"] = "1"
			serveChanges(srv)
			serveEncryptionModeChange(srv, cl)
			return c, srv, state
		},
		Values: map[string][2]any{
			// From "required" back to "optional", the API must get the change.
			"client_encryption_mode": {encryptionModeRequired, encryptionModeOptional},
			// min_nodes must be a multiple of replication_factor.
			"min_nodes":                 {9, 12},
			"replication_factor":        {2, 6},
			"scaling.instance_families": {[]any{"i4i", "i3"}, []any{"i3"}},
			"scaling.instance_types":    {[]any{scyllatest.InstanceType, scyllatest.LargeInstance}, []any{scyllatest.LargeInstance}},
		},
		DeleteOnly: []string{"backup_retention_days"},
	}
}

const encryptionModePath = clusterPath + "/encryption/mode"

// serveEncryptionModeChange answers a change of the client encryption mode of
// cl with request 21. The next read of the cluster has the new mode.
func serveEncryptionModeChange(srv *scyllatest.Server, cl *model.Cluster) {
	srv.Handle(http.MethodPut, encryptionModePath, func(_ *http.Request, body []byte) scyllatest.Response {
		var req struct{ Mode string }
		_ = json.Unmarshal(body, &req)
		changed := *cl
		changed.EncryptionMode = req.Mode
		srv.ServeCluster(&changed)
		return scyllatest.Response{Data: model.ClusterRequest{ID: 21, Status: "QUEUED"}}
	})
}

// serveChanges answers a rename, a resize, a scaling update and a delete of
// cluster 3, and completes the delete.
// The check compares only the requests, so the cluster does not change.
func serveChanges(srv *scyllatest.Server) {
	queued := model.ClusterRequest{ID: 21, Status: "QUEUED"}
	srv.Reply(http.MethodPatch, clusterPath+"/name", queued)
	srv.Reply(http.MethodPost, clusterPath+"/resize", queued)
	srv.Reply(http.MethodPut, clusterPath+"/dc/30/scaling", queued)
	// A second instance family, so that instance_families can change.
	srv.Reply(http.MethodGet, "/deployment/cloud-provider/1/region/1", model.CloudProviderInstances{
		Instances: append(slices.Clone(scyllatest.Instances), model.CloudProviderInstance{
			ID: 12, ExternalID: "i3.large", CloudProviderID: scyllatest.AWSProviderID, TotalStorage: 475, Family: "i3",
		}),
	})
	srv.ServeRequest(21, 3, "COMPLETED")
	srv.Reply(http.MethodPost, clusterPath+"/delete", model.ClusterRequest{ID: 22, Status: "QUEUED"})
	srv.ServeRequest(22, 3, "COMPLETED")
}
