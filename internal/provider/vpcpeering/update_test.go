package vpcpeering

import (
	"net/http"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateVPCPeering(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_vpc_peering", ResourceVPCPeering(), providertest.Fixture{
		Name: "aws",
		State: func() *terraform.InstanceState {
			return &terraform.InstanceState{ID: "pcx-1", Attributes: map[string]string{
				"id":                 "pcx-1",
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
			}}
		},
		Config: map[string]cty.Value{
			"cluster_id":       cty.NumberIntVal(7),
			"datacenter":       cty.StringVal("AWS_US_EAST_1"),
			"peer_vpc_id":      cty.StringVal("vpc-1"),
			"peer_cidr_blocks": cty.ListVal([]cty.Value{cty.StringVal("10.0.0.0/16")}),
			"peer_region":      cty.StringVal("us-east-1"),
			"peer_account_id":  cty.StringVal("123456789012"),
			"allow_cql":        cty.True,
		},
		Serve: func(t testing.TB) (any, *scyllatest.Server) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodDelete, "/account/1/cluster/7/network/vpc/peer/3", nil)
			return srv.Client(t), srv
		},
	})
}
