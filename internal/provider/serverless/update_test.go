package serverless

import (
	"net/http"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateServerlessCluster(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_serverless_cluster", ResourceServerlessCluster(), providertest.Fixture{
		Name: "serverless",
		State: func() *terraform.InstanceState {
			return &terraform.InstanceState{ID: "7", Attributes: map[string]string{
				"id":         "7",
				"cluster_id": "7",
				"name":       "serverless",
				"free_tier":  "true",
				"enable_dns": "true",
				"units":      "0",
				"hours":      "0",
			}}
		},
		Config: map[string]cty.Value{
			"cluster_id": cty.NumberIntVal(7),
			"name":       cty.StringVal("serverless"),
			"enable_dns": cty.True,
		},
		Serve: func(t testing.TB) (any, *scyllatest.Server) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodPost, "/account/1/cluster/7/delete", model.ClusterRequest{ID: 2, Status: "QUEUED"})
			return srv.Client(t), srv
		},
	})
}
