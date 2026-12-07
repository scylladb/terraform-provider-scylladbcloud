package allowlistrule

import (
	"net/http"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateAllowlistRule(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_allowlist_rule", ResourceAllowlistRule(), providertest.Fixture{
		Name: "rule",
		State: func() *terraform.InstanceState {
			return &terraform.InstanceState{ID: "57", Attributes: map[string]string{
				"id":         "57",
				"cluster_id": "7",
				"cidr_block": "192.0.2.20/32",
				"rule_id":    "57",
			}}
		},
		Config: map[string]cty.Value{
			"cluster_id": cty.NumberIntVal(7),
			"cidr_block": cty.StringVal("192.0.2.20/32"),
		},
		Serve: func(t testing.TB) (any, *scyllatest.Server) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodDelete, "/account/1/cluster/7/network/firewall/allowed/57", nil)
			return srv.Client(t), srv
		},
	})
}
