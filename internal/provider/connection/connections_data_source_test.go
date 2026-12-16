package connection

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func readConnections(t *testing.T, srv *scyllatest.Server) (*schema.ResourceData, diag.Diagnostics) {
	t.Helper()
	r := DataSourceClusterConnections()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{"cluster_id": 3})
	return d, r.ReadContext(t.Context(), d, srv.Client(t))
}

func TestReadConnections(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, connectionsPath, map[string]any{"connections": []map[string]any{
		{
			"id": 10, "name": "pl", "externalId": "", "clusterDcid": 99, "clusterId": 3,
			"cidrList": nil, "type": "AWS_PRIVATE_LINK", "status": "PENDING",
			"data": map[string]any{
				"serviceName":       "com.amazonaws.vpce.us-east-1.vpce-svc-1",
				"allowedPrincipals": []string{"arn:aws:iam::123456789012:root"},
				"proxyProtocolV2":   true,
			},
		},
		{
			"id": 9, "name": "tgw", "externalId": "tgw-attach-1", "clusterDcid": 30, "clusterId": 3,
			"cidrList": []string{"10.0.0.0/16"}, "type": "AWS_TGW_ATTACHMENT", "status": "ACTIVE",
			"data": map[string]any{"tgwid": "tgw-1", "ramarn": "arn:aws:ram::1:resource-share/1"},
		},
	}})

	d, diags := readConnections(t, srv)

	require.Empty(t, diags)
	require.Equal(t, "3", d.Id())
	require.Equal(t, []any{
		map[string]any{
			"id": "9", "name": "tgw", "external_id": "tgw-attach-1", "datacenter": "AWS_US_EAST_1",
			"cidrlist": []any{"10.0.0.0/16"}, "type": "AWS_TGW_ATTACHMENT", "status": "ACTIVE",
			"data": map[string]any{"tgwid": "tgw-1", "ramarn": "arn:aws:ram::1:resource-share/1"},
		},
		map[string]any{
			"id": "10", "name": "pl", "external_id": "", "datacenter": "",
			"cidrlist": []any{}, "type": "AWS_PRIVATE_LINK", "status": "PENDING",
			"data": map[string]any{
				"servicename":       "com.amazonaws.vpce.us-east-1.vpce-svc-1",
				"allowedprincipals": `["arn:aws:iam::123456789012:root"]`,
				"proxyprotocolv2":   "true",
			},
		},
	}, d.Get("connections"))
}

// The API refuses the list for a public cluster. Its error is the general
// error 000000, so the data source must not depend on it.
func TestReadConnectionsPublicCluster(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	cl := scyllatest.Cluster(3)
	cl.BroadcastType = "PUBLIC"
	srv.ServeCluster(cl)
	srv.Error(http.MethodGet, connectionsPath, "000000")

	d, diags := readConnections(t, srv)

	require.Empty(t, diags)
	require.Equal(t, "3", d.Id())
	require.Empty(t, d.Get("connections"))
}

func TestReadConnectionsError(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Error(http.MethodGet, connectionsPath, "000000")

	d, diags := readConnections(t, srv)

	require.True(t, diags.HasError())
	require.Equal(t, "Cannot read the connections of cluster 3", diags[0].Summary)
	require.Contains(t, diags[0].Detail, "000000")
	require.Empty(t, d.Id())
}
