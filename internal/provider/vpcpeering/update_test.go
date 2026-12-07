package vpcpeering

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateVPCPeering(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_vpc_peering", ResourceVPCPeering(), providertest.Fixture{
		Name: "aws",
		Config: map[string]any{
			"cluster_id":       7,
			"datacenter":       "AWS_US_EAST_1",
			"peer_vpc_id":      "vpc-1",
			"peer_cidr_blocks": []any{"10.0.0.0/16"},
			"peer_region":      "us-east-1",
			"peer_account_id":  "123456789012",
			"allow_cql":        true,
		},
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodDelete, "/account/1/cluster/7/network/vpc/peer/3", nil)
			state := providertest.State("pcx-1", map[string]string{
				"cluster_id":         "7",
				"datacenter":         "AWS_US_EAST_1",
				"peer_vpc_id":        "vpc-1",
				"peer_cidr_blocks.#": "1",
				"peer_cidr_blocks.0": "10.0.0.0/16",
				"peer_region":        "us-east-1",
				"peer_account_id":    "123456789012",
				"allow_cql":          "true",
				"vpc_peering_id":     "3",
				"connection_id":      "pcx-1",
			})
			return srv.Client(t), srv, state
		},
	})
}
