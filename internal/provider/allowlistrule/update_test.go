package allowlistrule

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateAllowlistRule(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_allowlist_rule", ResourceAllowlistRule(), providertest.Fixture{
		Name:   "rule",
		Config: ruleConfig(),
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			state := providertest.State("57", map[string]string{"cluster_id": "3", "cidr_block": "192.0.2.20/32", "rule_id": "57"})
			return srv.Client(t), srv, state
		},
	})
}
