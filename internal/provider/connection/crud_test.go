package connection

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

func TestMain(m *testing.M) {
	clusterConnectionRetryDelay = 0
	os.Exit(m.Run())
}

const (
	connectionsPath = "/account/1/cluster/3/network/vpc/connection"
	connectionPath  = connectionsPath + "/9"
)

func connectionConfig() map[string]any {
	return map[string]any{
		"cluster_id": 3,
		"name":       "tgw",
		"datacenter": "AWS_US_EAST_1",
		"type":       "AWS_TGW_ATTACHMENT",
		"cidrlist":   []any{"10.0.0.0/16"},
		"data":       map[string]any{"tgwid": "tgw-1", "ramarn": "arn:aws:ram::1:resource-share/1"},
	}
}

func testConnection(status string) model.ClusterConnection {
	return model.ClusterConnection{
		ID:          9,
		Name:        "tgw",
		ExternalID:  "tgw-attach-1",
		CIDRList:    []string{"10.0.0.0/16"},
		ClusterDCID: 30,
		ClusterID:   3,
		Data:        map[string]string{"TGWID": "tgw-1", "RAMARN": "arn:aws:ram::1:resource-share/1"},
		Status:      status,
		Type:        "AWS_TGW_ATTACHMENT",
	}
}

// serveCreate answers the requests of a create up to the new connection.
func serveCreate(srv *scyllatest.Server) {
	srv.ServeDatacenters(3)
	srv.Reply(http.MethodPost, connectionsPath, map[string]any{"id": 1, "connectionID": 9})
}

// serveStatusChange answers a PATCH of the connection, after which the
// connection has the requested status.
func serveStatusChange(t *testing.T, srv *scyllatest.Server) {
	srv.Handle(http.MethodPatch, connectionPath, func(_ *http.Request, body []byte) scyllatest.Response {
		var req model.ClusterConnectionUpdateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode the PATCH body: %v", err)
			return scyllatest.Response{Status: http.StatusBadRequest}
		}
		conn := testConnection(req.Status)
		conn.CIDRList = req.CIDRList
		// A new external ID shows that the state comes from the read after
		// the PATCH.
		conn.ExternalID = "tgw-attach-2"
		srv.Reply(http.MethodGet, connectionPath, conn)
		return scyllatest.Response{}
	})
}

func readConnection(t *testing.T, srv *scyllatest.Server, c *scylla.Client) *terraform.InstanceState {
	t.Helper()
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))
	state, diags := providertest.Read(t, ResourceClusterConnection(), c, providertest.State("9", map[string]string{"cluster_id": "3"}))
	require.False(t, diags.HasError(), "%v", diags)
	require.NotNil(t, state)
	return state
}

// importConnection imports connection 9 by its ID alone, as
// "terraform import" does.
func importConnection(ctx context.Context, c *scylla.Client) ([]*schema.ResourceData, error) {
	d := ResourceClusterConnection().TestResourceData()
	d.SetId("9")
	return ResourceClusterConnection().Importer.StateContext(ctx, d, c)
}

func TestCreateConnection(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	serveCreate(srv)
	srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))

	state, diags := providertest.Apply(t, ResourceClusterConnection(), c, nil, connectionConfig())

	require.False(t, diags.HasError(), "%v", diags)
	posts := srv.CallsTo(http.MethodPost, connectionsPath)
	require.Len(t, posts, 1)
	require.Equal(t, model.ClusterConnectionCreateRequest{
		Name:        "tgw",
		CIDRList:    []string{"10.0.0.0/16"},
		ClusterDCID: 30,
		Data:        map[string]string{"tgwid": "tgw-1", "ramarn": "arn:aws:ram::1:resource-share/1"},
		Type:        "AWS_TGW_ATTACHMENT",
	}, scyllatest.Body[model.ClusterConnectionCreateRequest](t, posts[0]))
	require.Empty(t, srv.CallsTo(http.MethodPatch, connectionPath))
	require.Equal(t, "9", state.ID)
	require.Equal(t, "tgw-attach-1", state.Attributes["external_id"])
	require.Equal(t, "ACTIVE", state.Attributes["status"])
}

// The API creates every connection as active, so an INACTIVE connection
// needs a status change after the create.
func TestCreateInactiveConnection(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	serveCreate(srv)
	srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))
	serveStatusChange(t, srv)

	config := connectionConfig()
	config["status"] = "INACTIVE"
	state, diags := providertest.Apply(t, ResourceClusterConnection(), c, nil, config)

	require.False(t, diags.HasError(), "%v", diags)
	patches := srv.CallsTo(http.MethodPatch, connectionPath)
	require.Len(t, patches, 1)
	require.JSONEq(t, `{"name":"tgw","cidrList":["10.0.0.0/16"],"status":"INACTIVE"}`, string(patches[0].Body))
	require.Equal(t, "INACTIVE", state.Attributes["status"])
}

func TestCreateConnectionErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		datacenter string
		createErr  string
		wantErr    string
		wantPosts  int
	}{
		{
			name:       "unknown datacenter",
			datacenter: "GCP_US_CENTRAL_1",
			wantErr: "unknown datacenter \"GCP_US_CENTRAL_1\" for cluster 3, expected one of: AWS_US_EAST_1\n\n" +
				diagerr.Configure,
		},
		{
			name:       "API rejects the create",
			datacenter: "AWS_US_EAST_1",
			createErr:  "080022",
			wantErr:    "API error 080022: Connection type is not enabled\n\n",
			wantPosts:  1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			serveCreate(srv)
			if tt.createErr != "" {
				srv.Error(http.MethodPost, connectionsPath, tt.createErr)
			}

			config := connectionConfig()
			config["datacenter"] = tt.datacenter

			// The plan checks the datacenter when it knows it, so the
			// test calls the create without a plan, as for a datacenter
			// that the plan did not know.
			r := ResourceClusterConnection()
			d := schema.TestResourceDataRaw(t, r.Schema, config)
			diags := r.CreateContext(context.Background(), d, c)

			require.True(t, diags.HasError())
			require.Equal(t, "Cannot create a cluster connection for cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
			require.Len(t, srv.CallsTo(http.MethodPost, connectionsPath), tt.wantPosts)
		})
	}
}

// The API created the connection, so the state must keep its ID. Terraform
// then marks it as tainted.
func TestCreateConnectionReadError(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		reads   []scyllatest.Response
		wantErr string
	}{
		{
			name:    "first read fails",
			reads:   []scyllatest.Response{{Error: "082003"}},
			wantErr: "the connection did not get the status ACTIVE: API error 082003",
		},
		{
			name:    "read after the wait fails",
			reads:   []scyllatest.Response{{Data: testConnection("ACTIVE")}, {Error: "082003"}},
			wantErr: "API error 082003: General error getting cluster connection",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			serveCreate(srv)
			srv.Sequence(http.MethodGet, connectionPath, tt.reads...)

			state, diags := providertest.Apply(t, ResourceClusterConnection(), c, nil, connectionConfig())

			require.NotNil(t, state)
			require.Equal(t, "9", state.ID)
			require.True(t, diags.HasError())
			require.Equal(t, "Cluster connection 9 of cluster 3 is not ready", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
		})
	}
}

func TestReadConnection(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)

	state := readConnection(t, srv, c)

	for k, want := range map[string]string{
		"cluster_id":  "3",
		"name":        "tgw",
		"datacenter":  "AWS_US_EAST_1",
		"type":        "AWS_TGW_ATTACHMENT",
		"status":      "ACTIVE",
		"external_id": "tgw-attach-1",
		"cidrlist.0":  "10.0.0.0/16",
		"data.tgwid":  "tgw-1",
		"data.ramarn": "arn:aws:ram::1:resource-share/1",
	} {
		require.Equal(t, want, state.Attributes[k], k)
	}
}

// An import has only the connection ID, so Read looks for the connection in
// every cluster.
func TestImportConnection(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.Reply(http.MethodGet, "/account/1/clusters", map[string][]model.ClusterSummary{"clusters": {{ID: 2, DCCount: 1}, {ID: 3, DCCount: 1}}})
	srv.Error(http.MethodGet, "/account/1/cluster/2/network/vpc/connection/9", "083002")
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))

	states, err := importConnection(t.Context(), c)

	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, 3, states[0].Get("cluster_id"))
	require.Equal(t, "AWS_US_EAST_1", states[0].Get("datacenter"))
}

func TestImportConnectionPrivateType(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		connType string
		data     map[string]any
	}{
		{
			connType: "AWS_PRIVATE_LINK",
			data: map[string]any{
				"AllowedPrincipals": []string{"arn:aws:iam::123456789012:root"},
				"SupportedRegions":  []string{"us-east-1"},
				"ServiceName":       "com.amazonaws.vpce.us-east-1.vpce-svc-0123456789abcdef0",
				"ProxyProtocolV2":   true,
			},
		},
		{
			connType: "GCP_PRIVATE_SERVICE_CONNECT",
			data: map[string]any{
				"ConsumerProjects":     []map[string]any{{"ProjectID": "my-project", "ConnectionLimit": 0}},
				"ConnectionPreference": "ACCEPT_AUTOMATIC",
				"ServiceAttachmentID":  "projects/my-project/regions/us-east1/serviceAttachments/scylla",
				"ProxyProtocolV2":      true,
			},
		},
	} {
		t.Run(tt.connType, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			srv.Reply(http.MethodGet, "/account/1/clusters", map[string][]model.ClusterSummary{"clusters": {{ID: 3, DCCount: 1}}})
			srv.ServeCluster(scyllatest.Cluster(3))
			conn := testConnection("ACTIVE")
			conn.Type = tt.connType
			srv.Reply(http.MethodGet, connectionPath, struct {
				model.ClusterConnection
				Data map[string]any `json:"data"`
			}{conn, tt.data})

			xfail.Run(t, "private connection data is decoded", func(t *xfail.T) {
				states, err := importConnection(t.Context(), c)

				require.ErrorContains(t, err, `type "`+tt.connType+`" is not supported by scylladbcloud_cluster_connection`)
				require.Empty(t, states)
			})
		})
	}
}

func TestImportConnectionClusterError(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.Reply(http.MethodGet, "/account/1/clusters", map[string][]model.ClusterSummary{"clusters": {{ID: 3, DCCount: 1}}})
	srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))
	srv.Error(http.MethodGet, "/account/1/cluster/3", "UNKNOWN_ERROR")

	_, err := importConnection(t.Context(), c)

	require.ErrorContains(t, err, "cannot read cluster 3: API error")
}

// The create finds the datacenter in any letter case, and the API returns
// its own letter case. Only another name replaces the connection.
func TestConnectionDatacenterCase(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		stateDC string
	}{
		{name: "configuration in another letter case", stateDC: "aws_us_east_1"},
		// A refresh of an earlier version stored the API name.
		{name: "state with the API name", stateDC: "AWS_US_EAST_1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			srv.ServeCluster(scyllatest.Cluster(3))
			// A replace plans a create, which looks up the datacenter.
			srv.ServeDatacenters(3)
			srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))
			config := connectionConfig()
			config["datacenter"] = "aws_us_east_1"

			state, diags := providertest.Read(t, ResourceClusterConnection(), c,
				providertest.State("9", map[string]string{"cluster_id": "3", "datacenter": tt.stateDC}))
			require.False(t, diags.HasError(), "%v", diags)
			require.Equal(t, tt.stateDC, state.Attributes["datacenter"])

			diff, err := providertest.Plan(t, ResourceClusterConnection(), c, state, config)
			require.NoError(t, err)
			require.True(t, diff == nil || diff.Empty(), "unexpected change: %v", diff)
		})
	}
}

func TestReadConnectionGone(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		serve func(*scyllatest.Server)
	}{
		// The API answers 083002 for a connection that is deleted or that
		// never existed.
		{name: "connection gone", serve: func(srv *scyllatest.Server) {
			srv.ServeCluster(scyllatest.Cluster(3))
			srv.Error(http.MethodGet, connectionPath, "083002")
		}},
		{name: "datacenter not found", serve: func(srv *scyllatest.Server) {
			srv.ServeCluster(scyllatest.Cluster(3))
			conn := testConnection("ACTIVE")
			conn.ClusterDCID = 31
			srv.Reply(http.MethodGet, connectionPath, conn)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			tt.serve(srv)

			state, diags := providertest.Read(t, ResourceClusterConnection(), srv.MetaClient(t),
				providertest.State("9", map[string]string{"cluster_id": "3"}))

			require.False(t, diags.HasError(), "%v", diags)
			require.Nil(t, state)
		})
	}
}

// The API answers 040001 or status DELETED for a DELETED cluster. Read
// removes the connection, and warns that the connection can still exist in a
// network that another cluster uses.
func TestReadConnectionClusterDeleted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		serve func(*scyllatest.Server)
	}{
		{name: "not found", serve: func(srv *scyllatest.Server) {
			srv.Fail(http.MethodGet, "/account/1/cluster/3", http.StatusNotFound, "NOT_FOUND")
		}},
		{name: "040001", serve: func(srv *scyllatest.Server) {
			srv.Error(http.MethodGet, "/account/1/cluster/3", "040001")
		}},
		{name: "status DELETED", serve: func(srv *scyllatest.Server) {
			cl := scyllatest.Cluster(3)
			cl.Status = "DELETED"
			srv.ServeCluster(cl)
			srv.Reply(http.MethodGet, connectionPath, testConnection("ACTIVE"))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			tt.serve(srv)

			state, diags := providertest.Read(t, ResourceClusterConnection(), c,
				providertest.State("9", map[string]string{"cluster_id": "3"}))

			require.False(t, diags.HasError(), "%v", diags)
			require.Nil(t, state)
			require.Len(t, diags, 1)
			require.Equal(t, diag.Warning, diags[0].Severity)
			require.Equal(t, "Cluster 3 of cluster connection 9 is deleted", diags[0].Summary)
		})
	}
}

// The API answers CLUSTER_DELETED also while the cluster is PENDING_DELETE.
// The delete of the cluster can keep the connection, so read keeps it in the
// state and warns.
func TestReadConnectionClusterDeleting(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Error(http.MethodGet, "/account/1/cluster/3", "CLUSTER_DELETED")

	state, diags := providertest.Read(t, ResourceClusterConnection(), srv.MetaClient(t),
		providertest.State("9", map[string]string{"cluster_id": "3", "name": "tgw"}))

	require.False(t, diags.HasError(), "%v", diags)
	require.NotNil(t, state)
	require.Equal(t, "9", state.ID)
	require.Equal(t, "tgw", state.Attributes["name"])
	require.Len(t, diags, 1)
	require.Equal(t, diag.Warning, diags[0].Severity)
	require.Contains(t, diags[0].Summary, "The delete of cluster 3 of cluster connection 9 is in progress")
}

// Other errors do not show that the connection is gone, so read fails and
// the connection stays in the state.
func TestReadConnectionAPIError(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		serve   func(*scyllatest.Server)
		wantErr string
	}{
		{name: "cluster", wantErr: "cannot read cluster 3: API error 040003", serve: func(srv *scyllatest.Server) {
			srv.Error(http.MethodGet, "/account/1/cluster/3", "040003")
		}},
		{name: "connection", wantErr: "API error 082003: General error getting cluster connection", serve: func(srv *scyllatest.Server) {
			srv.ServeCluster(scyllatest.Cluster(3))
			srv.Error(http.MethodGet, connectionPath, "082003")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			tt.serve(srv)

			_, diags := providertest.Read(t, ResourceClusterConnection(), srv.MetaClient(t),
				providertest.State("9", map[string]string{"cluster_id": "3"}))

			require.True(t, diags.HasError())
			require.Equal(t, "Cannot read cluster connection 9", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
		})
	}
}

func TestUpdateConnection(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := readConnection(t, srv, c)
	serveStatusChange(t, srv)

	config := connectionConfig()
	config["cidrlist"] = []any{"10.0.0.0/16", "10.1.0.0/16"}
	config["status"] = "INACTIVE"
	state, diags := providertest.Apply(t, ResourceClusterConnection(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	patches := srv.CallsTo(http.MethodPatch, connectionPath)
	require.Len(t, patches, 1)
	require.JSONEq(t, `{"name":"tgw","cidrList":["10.0.0.0/16","10.1.0.0/16"],"status":"INACTIVE"}`, string(patches[0].Body))
	require.Equal(t, "tgw-attach-2", state.Attributes["external_id"])
}

func TestUpdateConnectionAPIError(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := readConnection(t, srv, c)
	srv.Error(http.MethodPatch, connectionPath, "085015")

	config := connectionConfig()
	config["status"] = "INACTIVE"
	_, diags := providertest.Apply(t, ResourceClusterConnection(), c, state, config)

	require.True(t, diags.HasError())
	require.Equal(t, "Cannot update cluster connection 9 of cluster 3", diags[0].Summary)
	require.Contains(t, diags[0].Detail, "API error 085015: General error updating cluster connection")
	require.Len(t, srv.CallsTo(http.MethodPatch, connectionPath), 1)
}

// serveRecreate answers a PUT of the connection with cluster request 80,
// which ends with status. After a COMPLETED request, the connection has the
// sent data and a new external ID.
func serveRecreate(t *testing.T, srv *scyllatest.Server, status string) {
	srv.Handle(http.MethodPut, connectionPath, func(_ *http.Request, body []byte) scyllatest.Response {
		var req struct {
			Status string            `json:"status"`
			Data   map[string]string `json:"data"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode the PUT body: %v", err)
			return scyllatest.Response{Status: http.StatusBadRequest}
		}
		if status == "COMPLETED" {
			conn := testConnection(req.Status)
			conn.Data = req.Data
			conn.ExternalID = "tgw-attach-2"
			srv.Reply(http.MethodGet, connectionPath, conn)
		}
		return scyllatest.Response{Data: model.ClusterRequest{ID: 80, ClusterID: 3, Status: "QUEUED"}}
	})
	srv.ServeRequest(80, 3, status)
}

// Only a PUT changes the data of a connection. It sends the whole
// connection, so one PUT also applies the other changes.
func TestUpdateConnectionData(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := readConnection(t, srv, c)
	serveRecreate(t, srv, "COMPLETED")

	config := connectionConfig()
	config["data"] = map[string]any{"tgwid": "tgw-2", "ramarn": "arn:aws:ram::1:resource-share/1"}
	config["status"] = "INACTIVE"
	diff, err := providertest.Plan(t, ResourceClusterConnection(), c, state, config)
	require.NoError(t, err)
	require.False(t, diff.RequiresNew())
	require.True(t, diff.Attributes["external_id"].NewComputed, "the plan must not keep the old external ID")

	state, diags := providertest.Apply(t, ResourceClusterConnection(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	puts := srv.CallsTo(http.MethodPut, connectionPath)
	require.Len(t, puts, 1)
	require.JSONEq(t, `{"name":"tgw","cidrList":["10.0.0.0/16"],"status":"INACTIVE",`+
		`"data":{"tgwid":"tgw-2","ramarn":"arn:aws:ram::1:resource-share/1"}}`, string(puts[0].Body))
	require.Empty(t, srv.CallsTo(http.MethodPatch, connectionPath))
	require.NotEmpty(t, srv.CallsTo(http.MethodGet, "/account/1/cluster/request/80"))
	require.Equal(t, "tgw-2", state.Attributes["data.tgwid"])
	require.Equal(t, "tgw-attach-2", state.Attributes["external_id"])
}

// After a failed PUT, the connection is FAILED and has the new data, so the
// plan has only a change of status. The API refuses a PATCH of a FAILED
// connection, so the update sends the PUT again.
func TestUpdateFailedConnection(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Reply(http.MethodGet, connectionPath, testConnection("FAILED"))
	state, diags := providertest.Read(t, ResourceClusterConnection(), c, providertest.State("9", map[string]string{"cluster_id": "3"}))
	require.False(t, diags.HasError(), "%v", diags)
	serveRecreate(t, srv, "COMPLETED")

	diff, err := providertest.Plan(t, ResourceClusterConnection(), c, state, connectionConfig())
	require.NoError(t, err)
	require.True(t, diff.Attributes["external_id"].NewComputed, "the plan must not keep the old external ID")

	state, diags = providertest.Apply(t, ResourceClusterConnection(), c, state, connectionConfig())

	require.False(t, diags.HasError(), "%v", diags)
	puts := srv.CallsTo(http.MethodPut, connectionPath)
	require.Len(t, puts, 1)
	require.JSONEq(t, `{"name":"tgw","cidrList":["10.0.0.0/16"],"status":"ACTIVE",`+
		`"data":{"tgwid":"tgw-1","ramarn":"arn:aws:ram::1:resource-share/1"}}`, string(puts[0].Body))
	require.Empty(t, srv.CallsTo(http.MethodPatch, connectionPath))
	require.Equal(t, "ACTIVE", state.Attributes["status"])
	require.Equal(t, "tgw-attach-2", state.Attributes["external_id"])
}

// The PUT returns before the API makes the cloud resources. The update fails
// when the cluster request fails.
func TestUpdateConnectionDataRequestFails(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := readConnection(t, srv, c)
	serveRecreate(t, srv, "FAILED")

	config := connectionConfig()
	config["data"] = map[string]any{"tgwid": "tgw-2", "ramarn": "arn:aws:ram::1:resource-share/1"}
	_, diags := providertest.Apply(t, ResourceClusterConnection(), c, state, config)

	require.True(t, diags.HasError())
	require.Equal(t, "Cannot update cluster connection 9 of cluster 3", diags[0].Summary)
	require.Len(t, srv.CallsTo(http.MethodPut, connectionPath), 1)
}

// Data that the API does not keep must plan no change. Else the change comes
// back on every plan.
func TestPlanPeeringData(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		apiRegion  string // the default is the region of the cluster, us-east-1
		data       map[string]any
		wantChange bool
	}{
		// The API sets the region of the cluster.
		{name: "no region", data: map[string]any{"customervpcid": "vpc-1", "customeraccountid": "123456789012"}},
		// A peering without a region keeps its region.
		{name: "removed region", apiRegion: "us-west-2", data: map[string]any{"customervpcid": "vpc-1", "customeraccountid": "123456789012"}},
		// The API does not keep an empty value or a key of another type.
		{name: "key of TGW", data: map[string]any{
			"customervpcid": "vpc-1", "customeraccountid": "123456789012", "customervpcregion": "us-east-1", "tgwid": "tgw-1",
		}},
		{name: "empty region", data: map[string]any{
			"customervpcid": "vpc-1", "customeraccountid": "123456789012", "customervpcregion": "",
		}},
		{name: "other VPC", data: map[string]any{"customervpcid": "vpc-2", "customeraccountid": "123456789012"}, wantChange: true},
		{name: "other region", data: map[string]any{
			"customervpcid": "vpc-1", "customeraccountid": "123456789012", "customervpcregion": "us-west-2",
		}, wantChange: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			srv.ServeCluster(scyllatest.Cluster(3))
			conn := testConnection("ACTIVE")
			conn.Type = "AWS_VPC_PEERING"
			conn.Data = map[string]string{"CustomerVPCID": "vpc-1", "CustomerAccountID": "123456789012", "CustomerVPCRegion": "us-east-1"}
			if tt.apiRegion != "" {
				conn.Data["CustomerVPCRegion"] = tt.apiRegion
			}
			srv.Reply(http.MethodGet, connectionPath, conn)
			state, diags := providertest.Read(t, ResourceClusterConnection(), c, providertest.State("9", map[string]string{"cluster_id": "3"}))
			require.False(t, diags.HasError(), "%v", diags)

			config := connectionConfig()
			config["type"] = "AWS_VPC_PEERING"
			config["data"] = tt.data
			diff, err := providertest.Plan(t, ResourceClusterConnection(), c, state, config)

			require.NoError(t, err)
			require.Equal(t, tt.wantChange, diff != nil && !diff.Empty(), "%v", diff)
		})
	}
}

// A peering without customervpcregion keeps its region, also when another key
// changes. Without the region, the PUT would move the peering to the region of
// the cluster.
func TestUpdatePeeringKeepsRegion(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	conn := testConnection("ACTIVE")
	conn.Type = "AWS_VPC_PEERING"
	conn.Data = map[string]string{"CustomerVPCID": "vpc-1", "CustomerAccountID": "123456789012", "CustomerVPCRegion": "us-west-2"}
	srv.Reply(http.MethodGet, connectionPath, conn)
	state, diags := providertest.Read(t, ResourceClusterConnection(), c, providertest.State("9", map[string]string{"cluster_id": "3"}))
	require.False(t, diags.HasError(), "%v", diags)
	serveRecreate(t, srv, "COMPLETED")

	config := connectionConfig()
	config["type"] = "AWS_VPC_PEERING"
	config["data"] = map[string]any{"customervpcid": "vpc-2", "customeraccountid": "123456789012"}
	diff, err := providertest.Plan(t, ResourceClusterConnection(), c, state, config)
	require.NoError(t, err)
	require.NotContains(t, diff.Attributes, "data.customervpcregion", "the plan must not show a removed region")

	_, diags = providertest.Apply(t, ResourceClusterConnection(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	puts := srv.CallsTo(http.MethodPut, connectionPath)
	require.Len(t, puts, 1)
	var body struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(puts[0].Body, &body))
	require.Equal(t, map[string]string{
		"customervpcid": "vpc-2", "customeraccountid": "123456789012", "customervpcregion": "us-west-2",
	}, body.Data)
}

// The plan keeps all data of a new connection: the API refuses a key that it
// does not keep, and a value can be known only after apply.
func TestPlanNewConnectionData(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		data     cty.Value
		wantAttr string
	}{
		{
			name:     "key the API refuses",
			data:     cty.MapVal(map[string]cty.Value{"tgw_id": cty.StringVal("tgw-1")}),
			wantAttr: "data.tgw_id",
		},
		{
			name: "value known after apply",
			data: cty.MapVal(map[string]cty.Value{
				"tgwid":  cty.UnknownVal(cty.String),
				"ramarn": cty.StringVal("arn:aws:ram::1:resource-share/1"),
			}),
			wantAttr: "data.%",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			srv.ServeDatacenters(3)
			raw := providertest.RawConfig(t, ResourceClusterConnection(), connectionConfig()).AsValueMap()
			raw["data"] = tt.data

			diff, err := providertest.PlanRaw(t, ResourceClusterConnection(), c, nil, cty.ObjectVal(raw))

			require.NoError(t, err)
			require.NotNil(t, diff)
			require.Contains(t, diff.Attributes, tt.wantAttr)
		})
	}
}

func TestDeleteConnection(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		reply   scyllatest.Response
		polls   []scyllatest.Response // the reads of the wait for DELETED
		wantErr string
	}{
		{
			name:  "deleted",
			reply: scyllatest.Response{},
			polls: []scyllatest.Response{{Data: testConnection("DELETING")}, {Error: "083002"}},
		},
		{name: "already deleted", reply: scyllatest.Response{Error: "083002"}},
		{name: "API error", reply: scyllatest.Response{Error: "083003"}, wantErr: "API error 083003: General error deleting cluster connection"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodDelete, connectionPath, tt.reply)
			if tt.polls != nil {
				srv.Sequence(http.MethodGet, connectionPath, tt.polls...)
			}

			diags := providertest.Destroy(t, ResourceClusterConnection(), srv.Client(t),
				providertest.State("9", map[string]string{"cluster_id": "3"}))

			require.Len(t, srv.CallsTo(http.MethodDelete, connectionPath), 1)
			require.Len(t, srv.CallsTo(http.MethodGet, connectionPath), len(tt.polls))
			if tt.wantErr == "" {
				require.False(t, diags.HasError(), "%v", diags)
				return
			}
			require.True(t, diags.HasError())
			require.Equal(t, "Cannot delete cluster connection 9 of cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
		})
	}
}

// The status reads of the wait for DELETED use the context of the delete, which
// ends at the delete timeout.
func TestDeleteConnectionWaitDeadline(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodDelete, connectionPath, nil)
	srv.Sequence(http.MethodGet, connectionPath,
		scyllatest.Response{Data: testConnection("DELETING")}, scyllatest.Response{Error: "083002"})
	c := srv.Client(t)
	// The client timeout of each request would hide the deadline of the wait.
	c.HTTPClient.Timeout = 0
	var deadlines []time.Time
	scyllatest.OnRequest(c, func(r *http.Request) {
		if r.Method == http.MethodGet {
			deadline, _ := r.Context().Deadline()
			deadlines = append(deadlines, deadline)
		}
	})
	state := providertest.State("9", map[string]string{"cluster_id": "3"})
	timeout := 2 * time.Hour
	require.NoError(t, (&schema.ResourceTimeout{Delete: &timeout}).StateEncode(state))

	diags := providertest.Destroy(t, ResourceClusterConnection(), c, state)

	require.False(t, diags.HasError(), "%v", diags)
	require.Len(t, deadlines, 2)
	for _, d := range deadlines {
		require.False(t, d.IsZero(), "the status read has no deadline")
		require.Greater(t, time.Until(d), 90*time.Minute, "the status read must end at the delete timeout")
	}
}
