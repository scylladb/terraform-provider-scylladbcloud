package serverless

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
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
