package serverless

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateServerlessCluster(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_serverless_cluster", ResourceServerlessCluster(), providertest.Fixture{
		Name:   "serverless",
		Config: map[string]any{"cluster_id": 7, "name": "serverless", "enable_dns": true},
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodPost, "/account/1/cluster/7/delete", model.ClusterRequest{ID: 2, Status: "QUEUED"})
			state := providertest.State("7", map[string]string{
				"cluster_id": "7",
				"name":       "serverless",
				"free_tier":  "true",
				"enable_dns": "true",
				"units":      "0",
				"hours":      "0",
			})
			return srv.Client(t), srv, state
		},
	})
}
