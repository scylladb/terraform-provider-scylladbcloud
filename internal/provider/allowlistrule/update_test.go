package allowlistrule

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateAllowlistRule(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_allowlist_rule", ResourceAllowlistRule(), providertest.Fixture{
		Name:   "rule",
		Config: map[string]any{"cluster_id": 7, "cidr_block": "192.0.2.20/32"},
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodDelete, "/account/1/cluster/7/network/firewall/allowed/57", nil)
			state := providertest.State("57", map[string]string{"cluster_id": "7", "cidr_block": "192.0.2.20/32", "rule_id": "57"})
			return srv.Client(t), srv, state
		},
	})
}
