package cqlauth

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const connectPath = "/account/1/cluster/connect"

func connectInfo(broadcastType string) model.ClusterConnectionInformation {
	info := model.ClusterConnectionInformation{
		BroadcastType: broadcastType,
		Datacenters: []model.DatacenterConnection{
			{Name: "AWS_US_EAST_1", DNS: []string{"node-0.example.com", "node-1.example.com"}, PrivateIP: []string{"10.0.0.1"}, PublicIP: []string{"203.0.113.1"}},
			{Name: "AWS_EU_WEST_1", DNS: []string{"node-2.example.com"}, PrivateIP: []string{"10.1.0.1"}, PublicIP: []string{"203.0.113.2"}},
			{Name: "AWS_US_WEST_2"},
		},
	}
	info.Credentials.Username = "scylla"
	info.Credentials.Password = "secret"
	return info
}

func readCQLAuth(t *testing.T, broadcastType string, config map[string]any) (*schema.ResourceData, []string) {
	t.Helper()
	srv := scyllatest.New(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, connectPath, connectInfo(broadcastType))
	config["cluster_id"] = 3
	d := schema.TestResourceDataRaw(t, DataSourceCQLAuth().Schema, config)

	var errs []string
	for _, x := range dataSourceCQLAuthRead(t.Context(), d, srv.Client(t)) {
		errs = append(errs, x.Summary+"\n"+x.Detail)
	}
	connects := srv.CallsTo(http.MethodGet, connectPath)
	require.Len(t, connects, 1)
	require.Equal(t, "clusterId=3", connects[0].Query)
	return d, errs
}

func TestReadCQLAuth(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		broadcastType string
		config        map[string]any
		wantDC        string
		wantSeeds     string
	}{
		{
			name: "DNS names of the first datacenter", broadcastType: "PUBLIC", config: map[string]any{},
			wantDC: "AWS_US_EAST_1", wantSeeds: "node-0.example.com,node-1.example.com",
		},
		{
			name: "named datacenter", broadcastType: "PUBLIC", config: map[string]any{"datacenter": "aws_eu_west_1"},
			wantDC: "AWS_EU_WEST_1", wantSeeds: "node-2.example.com",
		},
		{
			name: "private IPs", broadcastType: "PRIVATE", config: map[string]any{"datacenter": "AWS_EU_WEST_1", "dns": false},
			wantDC: "AWS_EU_WEST_1", wantSeeds: "10.1.0.1",
		},
		{
			name: "public IPs", broadcastType: "PUBLIC", config: map[string]any{"dns": false},
			wantDC: "AWS_US_EAST_1", wantSeeds: "203.0.113.1",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, errs := readCQLAuth(t, tt.broadcastType, tt.config)

			require.Empty(t, errs)
			require.Equal(t, tt.wantSeeds, d.Id())
			require.Equal(t, tt.wantSeeds, d.Get("seeds"))
			require.Equal(t, tt.wantDC, d.Get("datacenter"))
			require.Equal(t, "cluster-3", d.Get("cluster_name"))
			require.Equal(t, "scylla", d.Get("username"))
			require.Equal(t, "secret", d.Get("password"))
		})
	}
}

func TestReadCQLAuthErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		config  map[string]any
		wantErr string
	}{
		{
			name:    "unknown datacenter",
			config:  map[string]any{"datacenter": "GCP_US_CENTRAL_1"},
			wantErr: "Cannot read the connection details of cluster 3\nthe cluster has no datacenter \"GCP_US_CENTRAL_1\"\n\n" + diagerr.Configure,
		},
		{
			name:   "no DNS names",
			config: map[string]any{"datacenter": "AWS_US_WEST_2"},
			wantErr: "Cannot read the connection details of cluster 3\nthe API sent no DNS names for datacenter \"AWS_US_WEST_2\": set \"dns\" to false to get the IP addresses\n\n" +
				diagerr.Configure,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, errs := readCQLAuth(t, "PUBLIC", tt.config)

			require.Equal(t, []string{tt.wantErr}, errs)
		})
	}
}

func TestReadCQLAuthAPIErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		serve   func(*scyllatest.Server)
		wantErr string
	}{
		{name: "cluster", serve: func(srv *scyllatest.Server) {
			srv.Error(http.MethodGet, "/account/1/cluster/3", "040003")
		}, wantErr: "API error 040003"},
		{name: "connection details", serve: func(srv *scyllatest.Server) {
			srv.ServeCluster(scyllatest.Cluster(3))
			srv.Error(http.MethodGet, connectPath, "000000")
		}, wantErr: "API error 000000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			tt.serve(srv)
			d := schema.TestResourceDataRaw(t, DataSourceCQLAuth().Schema, map[string]any{"cluster_id": 3})

			diags := dataSourceCQLAuthRead(t.Context(), d, srv.Client(t))

			require.True(t, diags.HasError())
			require.Equal(t, "Cannot read the connection details of cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
			require.Empty(t, d.Id())
		})
	}
}
