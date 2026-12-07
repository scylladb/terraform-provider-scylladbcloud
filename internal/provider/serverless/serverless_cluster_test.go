package serverless

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

// The schema has no status and no request_id, so the read must not set them.
func TestServerlessRead(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, "/account/1/cluster/3/request", []model.ClusterRequest{{ID: 11, Status: "COMPLETED"}})
	dc := model.Datacenter{ID: 5}
	srv.Reply(http.MethodGet, "/account/1/cluster/3", map[string]model.Cluster{
		"cluster": {ID: 3, Datacenter: &dc, Datacenters: []model.Datacenter{dc}},
	})
	srv.Reply(http.MethodGet, "/account/1/cluster/3/dc/5", dc)

	state, diags := providertest.Read(t, ResourceServerlessCluster(), srv.Client(t), providertest.State("3", nil))

	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "3", state.Attributes["cluster_id"])
}

// A delete is not sent again after an unclear error, but the API can still
// run it. The next destroy then gets "cluster deleted", and must succeed.
func TestServerlessDeleteOfDeletedCluster(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Fail(http.MethodPost, "/account/1/cluster/3/delete", http.StatusBadRequest, "040001")
	d := ResourceServerlessCluster().TestResourceData()
	d.SetId("3")
	require.NoError(t, d.Set("name", "test"))

	diags := resourceServerlessClusterDelete(context.Background(), d, srv.Client(t))

	require.False(t, diags.HasError(), "%v", diags)
	require.Len(t, srv.CallsTo(http.MethodPost, "/account/1/cluster/3/delete"), 1)
}

// A cluster deleted outside Terraform leaves the state, so that the next plan
// creates it again. Any other error keeps the cluster in the state.
func TestServerlessReadOfDeletedCluster(t *testing.T) {
	t.Parallel()
	const requestsPath = "/account/1/cluster/3/request"
	completed := []model.ClusterRequest{{ID: 11, ClusterID: 3, Status: "COMPLETED"}}
	for _, tt := range []struct {
		name  string
		serve func(*scyllatest.Server)
		// kept is true when read must keep the cluster in the state.
		kept    bool
		wantErr string
		xfail   string
	}{
		{name: "deleted", serve: func(srv *scyllatest.Server) {
			srv.Error(http.MethodGet, requestsPath, "040001")
		}, xfail: "CLOUD-5780"},
		// The API answers CLUSTER_DELETED also while the cluster is
		// PENDING_DELETE. Read keeps the cluster until it is DELETED, so
		// that a destroy after a destroy that timed out still waits for the
		// delete.
		{name: "delete in progress", serve: func(srv *scyllatest.Server) {
			srv.Reply(http.MethodGet, requestsPath, completed)
			srv.Error(http.MethodGet, "/account/1/cluster/3", "CLUSTER_DELETED")
		}, kept: true, xfail: "CLOUD-5780"},
		{name: "status DELETED", serve: func(srv *scyllatest.Server) {
			srv.Reply(http.MethodGet, requestsPath, completed)
			cl := scyllatest.Cluster(3)
			cl.Status = "DELETED"
			srv.ServeCluster(cl)
		}, xfail: "CLOUD-5780"},
		{name: "deleted during the create", serve: func(srv *scyllatest.Server) {
			srv.Reply(http.MethodGet, requestsPath, []model.ClusterRequest{{ID: 11, ClusterID: 3, Status: "IN_PROGRESS"}})
			srv.Error(http.MethodGet, "/account/1/cluster/request/11", "040001")
		}, xfail: "CLOUD-5780"},
		{name: "API error", serve: func(srv *scyllatest.Server) {
			srv.Fail(http.MethodGet, requestsPath, http.StatusInternalServerError, "040023")
		}, wantErr: "error reading serverless cluster request"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// setup fails the test also in an xfail case.
			test := func(t testing.TB, setup *testing.T) {
				srv := scyllatest.New(setup)
				tt.serve(srv)

				state, diags := providertest.Read(setup, ResourceServerlessCluster(), srv.Client(setup),
					providertest.State("3", map[string]string{"name": "test"}))

				if tt.wantErr != "" {
					require.True(t, diags.HasError())
					require.Contains(t, diags[0].Summary, tt.wantErr)
					return
				}
				require.False(t, diags.HasError(), "%v", diags)
				if tt.kept {
					require.NotNil(t, state)
					require.Equal(t, "3", state.ID)
					return
				}
				require.Nil(t, state)
			}
			if tt.xfail != "" {
				xfail.Run(t, tt.xfail, func(x *xfail.T) { test(x, x.T) })
				return
			}
			test(t, t)
		})
	}
}
