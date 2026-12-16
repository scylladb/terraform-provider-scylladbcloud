package vpcpeering

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func readVPCPeerings(t *testing.T, srv *scyllatest.Server) (*schema.ResourceData, diag.Diagnostics) {
	t.Helper()
	r := DataSourceVPCPeerings()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{"cluster_id": 3})
	return d, r.ReadContext(t.Context(), d, srv.Client(t))
}

func TestReadVPCPeerings(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, "/account/1/cluster/3/network/vpc/peer", []map[string]any{
		{
			"id": 6, "externalId": "peer-2", "dcId": 99, "vpcId": "app", "ownerId": "my-project",
			"cidrList": []string{"10.2.0.0/16"},
			"allowCql": false, "status": "ACTIVE", "networkName": "scylla-net", "projectId": "scylla-project",
		},
		{
			"id": 5, "externalId": "pcx-1", "dcId": 30, "vpcId": "vpc-1", "ownerId": "123456789012",
			"regionId": 1, "region": "us-east-1", "cidrList": []string{"10.0.0.0/16", "10.1.0.0/16"},
			"allowCql": true, "status": "PENDING_ACCEPTANCE", "networkName": "", "projectId": "",
		},
	})

	d, diags := readVPCPeerings(t, srv)

	require.Empty(t, diags)
	require.Equal(t, "3", d.Id())
	require.Equal(t, []any{
		map[string]any{
			"vpc_peering_id": 5, "connection_id": "pcx-1", "datacenter": "AWS_US_EAST_1",
			"peer_vpc_id": "vpc-1", "peer_account_id": "123456789012", "peer_region": "us-east-1",
			"peer_cidr_blocks": []any{"10.0.0.0/16", "10.1.0.0/16"},
			"allow_cql":        true, "network_link": "", "status": "PENDING_ACCEPTANCE",
		},
		map[string]any{
			"vpc_peering_id": 6, "connection_id": "peer-2", "datacenter": "",
			"peer_vpc_id": "app", "peer_account_id": "my-project", "peer_region": "",
			"peer_cidr_blocks": []any{"10.2.0.0/16"},
			"allow_cql":        false, "network_link": "projects/scylla-project/global/networks/scylla-net", "status": "ACTIVE",
		},
	}, d.Get("vpc_peerings"))
}

// The API refuses the list for a public cluster with error 041104.
func TestReadVPCPeeringsPublicCluster(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	cl := scyllatest.Cluster(3)
	cl.BroadcastType = "PUBLIC"
	srv.ServeCluster(cl)
	srv.Error(http.MethodGet, "/account/1/cluster/3/network/vpc/peer", "041104")

	d, diags := readVPCPeerings(t, srv)

	require.Empty(t, diags)
	require.Equal(t, "3", d.Id())
	require.Empty(t, d.Get("vpc_peerings"))
}

func TestReadVPCPeeringsError(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Error(http.MethodGet, "/account/1/cluster/3/network/vpc/peer", "040001")

	d, diags := readVPCPeerings(t, srv)

	require.True(t, diags.HasError())
	require.Equal(t, "Cannot read the VPC peerings of cluster 3", diags[0].Summary)
	require.Contains(t, diags[0].Detail, "040001")
	require.Empty(t, d.Id())
}
