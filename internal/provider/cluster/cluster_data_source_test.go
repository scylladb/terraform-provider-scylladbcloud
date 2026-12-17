package cluster

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

var (
	clustersPath      = fmt.Sprintf("/account/%d/clusters", scyllatest.AccountID)
	dataClusterPath   = fmt.Sprintf("/account/%d/cluster/3", scyllatest.AccountID)
	dataClusterCAPath = dataClusterPath + "/certificate"
)

// serveClusterList answers the cluster list with clusters, and with one
// error entry per unreadable cluster.
func serveClusterList(srv *scyllatest.Server, unreadable int, clusters ...model.ClusterSummary) {
	entries := make([]any, 0, len(clusters)+unreadable)
	for _, c := range clusters {
		entries = append(entries, c)
	}
	for range unreadable {
		entries = append(entries, map[string]string{"error": "cannot read the cluster"})
	}
	srv.Reply(http.MethodGet, clustersPath, map[string]any{"clusters": entries})
}

// twoDCCluster is cluster 3 with a second datacenter, as the enriched
// cluster GET sends it while a third datacenter (ID 32) is added: the API
// leaves out that datacenter, but sends its ACTIVE nodes. Datacenter 31 also
// has a vector search node. The API sends datacenters and nodes in no fixed
// order.
func twoDCCluster() *model.Cluster {
	cl := scyllatest.Cluster(3)
	cl.UserAPIInterface = "ALTERNATOR"
	cl.AlternatorWriteIsolation = "always"
	cl.EncryptionAtRest = &model.EncryptionAtRest{Provider: "aws", KeyID: "key-1"}
	cl.Datacenters[0].Region = &model.CloudProviderRegion{ExternalID: scyllatest.AWSRegion}
	cl.Datacenters[0].AccountCloudProviderCredentialID = 1001
	cl.Datacenters = []model.Datacenter{{
		ID: 31, Name: "AWS_EU_WEST_1", ReplicationFactor: 3, CIDRBlock: "172.32.0.0/16",
		Region: &model.CloudProviderRegion{ExternalID: "eu-west-1"}, AccountCloudProviderCredentialID: 5,
	}, cl.Datacenters[0]}
	cl.Nodes = []model.Node{
		{ID: 5, DatacenterID: 31, PrivateIP: "10.1.0.2", ZoneID: "euw1-az2"},
		{ID: 2, DatacenterID: 31, PrivateIP: "10.1.0.1", ZoneID: "euw1-az1"},
		{ID: 3, DatacenterID: 31, NodeType: model.NodeTypeVectorSearch, PublicIP: "203.0.113.9"},
		{ID: 4, DatacenterID: 32, PrivateIP: "10.2.0.1"},
		{
			ID: 1, DatacenterID: 30, DNS: "node-0.example.com", PrivateIP: "10.0.0.1", ZoneID: "use1-az1",
			Instance: &model.CloudProviderInstance{ExternalID: scyllatest.InstanceType, TotalStorage: scyllatest.InstanceDiskSize},
		},
	}
	return cl
}

func readClusterDataSource(t *testing.T, srv *scyllatest.Server, config map[string]any) (*schema.ResourceData, diag.Diagnostics) {
	t.Helper()
	d := schema.TestResourceDataRaw(t, DataSourceCluster().Schema, config)
	return d, dataSourceClusterRead(t.Context(), d, srv.MetaClient(t))
}

// The read by name finds the ID in the list and reads the cluster with the
// public cluster and certificate GETs alone. The scyllatest server fails the
// test on the datacenter GET of Client.GetCluster, which is not public.
func TestReadClusterDataSourceByName(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	serveClusterList(srv, 0,
		model.ClusterSummary{ID: 2, ClusterName: "cluster-2"},
		model.ClusterSummary{ID: 3, ClusterName: "cluster-3"},
	)
	srv.Reply(http.MethodGet, dataClusterPath, model.ClusterDetails{Cluster: *twoDCCluster()})
	srv.Reply(http.MethodGet, dataClusterCAPath, map[string]string{"format": "PEM", "content": "cert"})

	d, diags := readClusterDataSource(t, srv, map[string]any{"name": "cluster-3"})

	require.Empty(t, diags)
	require.Equal(t, "3", d.Id())
	require.Equal(t, 3, d.Get("cluster_id"))
	require.Equal(t, "AWS", d.Get("cloud"))
	require.Equal(t, true, d.Get("enable_vpc_peering"))
	require.Equal(t, "optional", d.Get("client_encryption_mode"))
	require.Equal(t, "cert", d.Get("ca_certificate"))
	require.Equal(t, []any{map[string]any{"enabled": true, "provider": "aws", "key_id": "key-1"}}, d.Get("encryption_at_rest"))
	require.Equal(t, "always", d.Get("alternator_write_isolation"))
	require.Equal(t, []any{
		map[string]any{"name": "AWS_US_EAST_1", "region": "us-east-1", "cidr_block": "172.31.0.0/16", "replication_factor": 0, "byoa_id": 1001},
		map[string]any{"name": "AWS_EU_WEST_1", "region": "eu-west-1", "cidr_block": "172.32.0.0/16", "replication_factor": 3, "byoa_id": 0},
	}, d.Get("datacenters"))
	require.Equal(t, []any{
		map[string]any{
			"datacenter": "AWS_US_EAST_1", "node_type": "i4i.large", "node_disk_size": scyllatest.InstanceDiskSize, "availability_zone_id": "use1-az1",
			"dns_name": "node-0.example.com", "private_ip": "10.0.0.1", "public_ip": "",
		},
		map[string]any{
			"datacenter": "AWS_EU_WEST_1", "node_type": "", "node_disk_size": 0, "availability_zone_id": "euw1-az1",
			"dns_name": "", "private_ip": "10.1.0.1", "public_ip": "",
		},
		map[string]any{
			"datacenter": "AWS_EU_WEST_1", "node_type": "", "node_disk_size": 0, "availability_zone_id": "euw1-az2",
			"dns_name": "", "private_ip": "10.1.0.2", "public_ip": "",
		},
	}, d.Get("nodes"))
}

// An unreadable cluster does not stop the read of a cluster that is not in
// BOOTSTRAP_ERROR.
func TestReadClusterDataSourceByNameUnreadable(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	serveClusterList(srv, 1, model.ClusterSummary{ID: 3, ClusterName: "cluster-3", Status: "ACTIVE"})
	srv.Reply(http.MethodGet, dataClusterPath, model.ClusterDetails{Cluster: *twoDCCluster()})
	srv.Reply(http.MethodGet, dataClusterCAPath, map[string]string{"format": "PEM", "content": "cert"})

	d, diags := readClusterDataSource(t, srv, map[string]any{"name": "cluster-3"})

	require.Equal(t, diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  "The API could not read 1 of the clusters of the account",
		Detail: `Cluster 3 is the only readable cluster with the name "cluster-3". ` +
			"If it is not the correct cluster, set cluster_id instead of name.",
	}}, diags)
	require.Equal(t, "3", d.Id())
}

func TestReadClusterDataSourceNameErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		unreadable int
		clusters   []model.ClusterSummary
		wantDetail string
	}{
		{
			name:       "no match",
			clusters:   []model.ClusterSummary{{ID: 2, ClusterName: "Cluster-3"}},
			wantDetail: "no cluster of the account has this name\n\nCorrect the name. Names are case-sensitive.",
		},
		{
			name:       "no match, unreadable clusters",
			unreadable: 2,
			wantDetail: "no cluster in the list has this name, but the API could not read 2 of the clusters of the account",
		},
		{
			name:       "failed match, unreadable clusters",
			unreadable: 1,
			clusters:   []model.ClusterSummary{{ID: 3, ClusterName: "cluster-3", Status: "BOOTSTRAP_ERROR"}},
			wantDetail: "cluster 3 has this name, but its create failed, and the API could not read 1 of the clusters of the account, which can have the same name\n\nTry again later, or set cluster_id instead of name.",
		},
		{
			name:       "two matches",
			clusters:   []model.ClusterSummary{{ID: 3, ClusterName: "cluster-3"}, {ID: 4, ClusterName: "cluster-3"}},
			wantDetail: "clusters [3 4] have this name\n\nSet cluster_id instead of name to select one of them.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			serveClusterList(srv, tt.unreadable, tt.clusters...)

			_, diags := readClusterDataSource(t, srv, map[string]any{"name": "cluster-3"})

			require.Len(t, diags, 1)
			require.Equal(t, `Cannot find the cluster with the name "cluster-3"`, diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantDetail)
		})
	}
}

func TestReadClusterDataSourceByIDErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, code, wantDetail string
	}{
		{name: "deleted", code: "CLUSTER_DELETED", wantDetail: "the cluster is deleted"},
		{name: "other account", code: "000002", wantDetail: "the account of the API token has no cluster with this ID\n\nCorrect cluster_id."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Error(http.MethodGet, dataClusterPath, tt.code)

			_, diags := readClusterDataSource(t, srv, map[string]any{"cluster_id": 3})

			require.Len(t, diags, 1)
			require.Equal(t, "Cannot read cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantDetail)
		})
	}
}

func TestReadClusterDataSourceCACertificate(t *testing.T) {
	t.Parallel()

	read := func(t *testing.T, status, code string) (*schema.ResourceData, diag.Diagnostics) {
		t.Helper()
		srv := scyllatest.New(t)
		cl := twoDCCluster()
		cl.Status = status
		srv.Reply(http.MethodGet, dataClusterPath, model.ClusterDetails{Cluster: *cl})
		if code != "" {
			srv.Error(http.MethodGet, dataClusterCAPath, code)
		}
		return readClusterDataSource(t, srv, map[string]any{"cluster_id": 3})
	}

	t.Run("encryption disabled", func(t *testing.T) {
		t.Parallel()
		d, diags := read(t, "ACTIVE", "041201")
		require.Empty(t, diags)
		require.Empty(t, d.Get("ca_certificate"))
	})

	// The API has no certificate yet. The scyllatest server fails the test on
	// a certificate GET.
	t.Run("cluster not active", func(t *testing.T) {
		t.Parallel()
		d, diags := read(t, "BOOTSTRAPPING", "")
		require.Empty(t, diags)
		require.Empty(t, d.Get("ca_certificate"))
	})

	// An empty value would replace a good certificate in the configuration of
	// a client.
	t.Run("other error", func(t *testing.T) {
		t.Parallel()
		_, diags := read(t, "ACTIVE", "041200")
		require.Len(t, diags, 1)
		require.Equal(t, "Cannot read the CA certificate of cluster 3", diags[0].Summary)
	})
}
