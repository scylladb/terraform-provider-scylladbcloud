package connection

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateConnectionFields(t *testing.T) {
	t.Parallel()

	config := connectionConfig()
	config["status"] = "ACTIVE"
	providertest.CheckInPlaceFields(t, "scylladbcloud_cluster_connection", ResourceClusterConnection(), providertest.Fixture{
		Name:   "tgw",
		Config: config,
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			state := readConnection(t, srv, c)
			serveStatusChange(t, srv)
			serveRecreate(t, srv, "COMPLETED")
			return c, srv, state
		},
		Values: map[string][2]any{
			"status": {"INACTIVE", "ACTIVE"},
			// The API does not keep the key that CheckInPlaceFields adds.
			"data": {
				map[string]any{"tgwid": "tgw-2", "ramarn": "arn:aws:ram::1:resource-share/1"},
				map[string]any{"tgwid": "tgw-3", "ramarn": "arn:aws:ram::1:resource-share/1"},
			},
		},
	})
}
