package connection

import (
	"net/http"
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
			srv.Handle(http.MethodDelete, connectionPath, func(*http.Request, []byte) scyllatest.Response {
				srv.Fail(http.MethodGet, connectionPath, http.StatusNotFound, "NOT_FOUND")
				return scyllatest.Response{}
			})
			// Connection 9 is not in the clusters of the new cluster_id values.
			for _, id := range []string{"4", "5"} {
				srv.Fail(http.MethodPatch, "/account/1/cluster/"+id+"/network/vpc/connection/9", http.StatusNotFound, "NOT_FOUND")
			}
			return c, srv, state
		},
		Values: map[string][2]any{
			"status": {"INACTIVE", "ACTIVE"},
		},
	})
}
