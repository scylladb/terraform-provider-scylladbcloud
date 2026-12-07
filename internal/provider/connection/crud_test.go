package connection

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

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
			wantErr:    `unable to find "GCP_US_CENTRAL_1" datacenter`,
		},
		{
			name:       "API rejects the create",
			datacenter: "AWS_US_EAST_1",
			createErr:  "UNKNOWN_ERROR",
			wantErr:    "error creating cluster connection",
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
			require.Contains(t, diags[0].Summary, tt.wantErr)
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
			reads:   []scyllatest.Response{{Error: "UNKNOWN_ERROR"}},
			wantErr: `error waiting for cluster connection to become "ACTIVE"`,
		},
		{
			name:    "read after the wait fails",
			reads:   []scyllatest.Response{{Data: testConnection("ACTIVE")}, {Error: "UNKNOWN_ERROR"}},
			wantErr: "error reading cluster connection 9",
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
			require.Contains(t, diags[0].Summary, tt.wantErr)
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

	require.ErrorContains(t, err, "error reading cluster 3")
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

// The API answers CLUSTER_DELETED while the cluster is PENDING_DELETE and
// 040001 when it is DELETED.
func TestReadConnectionClusterDeleted(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"CLUSTER_DELETED", "040001"} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			xfail.Run(t, "CLOUD-6166", func(t *xfail.T) {
				srv := scyllatest.New(t.T)
				c := srv.MetaClient(t.T)
				srv.Error(http.MethodGet, "/account/1/cluster/3", code)

				state, diags := providertest.Read(t.T, ResourceClusterConnection(), c,
					providertest.State("9", map[string]string{"cluster_id": "3"}))

				require.False(t, diags.HasError(), "%v", diags)
				require.Nil(t, state)
			})
		})
	}
}

func TestReadConnectionAPIError(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.ServeCluster(scyllatest.Cluster(3))
	srv.Error(http.MethodGet, connectionPath, "082003")

	_, diags := providertest.Read(t, ResourceClusterConnection(), srv.MetaClient(t),
		providertest.State("9", map[string]string{"cluster_id": "3"}))

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Summary, "error reading cluster connection 9")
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
	srv.Error(http.MethodPatch, connectionPath, "UNKNOWN_ERROR")

	config := connectionConfig()
	config["status"] = "INACTIVE"
	_, diags := providertest.Apply(t, ResourceClusterConnection(), c, state, config)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Summary, "error updating cluster connection")
	require.Len(t, srv.CallsTo(http.MethodPatch, connectionPath), 1)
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
		{name: "API error", reply: scyllatest.Response{Error: "UNKNOWN_ERROR"}, wantErr: "error deleting cluster connection"},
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
			require.Contains(t, diags[0].Summary, tt.wantErr)
		})
	}
}
