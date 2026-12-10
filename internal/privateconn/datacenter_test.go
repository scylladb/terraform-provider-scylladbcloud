package privateconn_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const dcsPath = "/account/1/cluster/3/dcs"

var plKind = privateconn.Kind{
	ResourceType: "scylladbcloud_aws_private_link",
	ConnType:     "AWS_PRIVATE_LINK",
	Cloud:        "AWS",
}

func aws(id int64, name string) model.Datacenter {
	return model.Datacenter{ID: id, Name: name, CloudProvider: &model.CloudProvider{Name: "AWS"}}
}

func gcp(id int64, name string) model.Datacenter {
	return model.Datacenter{ID: id, Name: name, CloudProvider: &model.CloudProvider{Name: "GCP"}}
}

// serveDatacenters answers the datacenter list with hand-made rows.
func serveDatacenters(srv *scyllatest.Server, dcs ...model.Datacenter) {
	srv.Reply(http.MethodGet, dcsPath, model.Datacenters{Datacenters: dcs})
}

func TestResolveDatacenter(t *testing.T) {
	srv := scyllatest.New(t)
	serveDatacenters(srv, aws(30, "AWS_US_EAST_1"), gcp(31, "GCP_EU_WEST_1"))
	c := srv.Client(t)

	t.Run("any letter case", func(t *testing.T) {
		dc, err := privateconn.ResolveDatacenter(context.Background(), c, plKind, 3, "aws_us_east_1")
		require.NoError(t, err)
		require.Equal(t, int64(30), dc.ID)
	})

	t.Run("not found lists the names", func(t *testing.T) {
		_, err := privateconn.ResolveDatacenter(context.Background(), c, plKind, 3, "nope")
		require.EqualError(t, err, `datacenter "nope" was not found in cluster 3; `+
			`its ACTIVE datacenters are: AWS_US_EAST_1, GCP_EU_WEST_1. `+
			`Use scylladbcloud_cluster.<name>.datacenter or the name shown in the ScyllaDB Cloud console`)
	})

	t.Run("other cloud", func(t *testing.T) {
		_, err := privateconn.ResolveDatacenter(context.Background(), c, plKind, 3, "GCP_EU_WEST_1")
		require.EqualError(t, err, `scylladbcloud_aws_private_link needs a datacenter on AWS, `+
			`and datacenter GCP_EU_WEST_1 of cluster 3 runs on GCP`)
	})

	t.Run("no cloud provider skips the check", func(t *testing.T) {
		srv := scyllatest.New(t)
		serveDatacenters(srv, model.Datacenter{ID: 32, Name: "GCP_EU_WEST_1"})

		dc, err := privateconn.ResolveDatacenter(context.Background(), srv.Client(t), plKind, 3, "GCP_EU_WEST_1")
		require.NoError(t, err)
		require.Equal(t, int64(32), dc.ID)
	})

	t.Run("list error", func(t *testing.T) {
		srv := scyllatest.New(t)
		srv.Error(http.MethodGet, dcsPath, "000002")

		_, err := privateconn.ResolveDatacenter(context.Background(), srv.Client(t), plKind, 3, "AWS_US_EAST_1")
		require.ErrorContains(t, err, "cannot list the datacenters of cluster 3: ")
		require.Equal(t, "000002", scylla.APICode(err))
	})
}

func TestDatacenterName(t *testing.T) {
	srv := scyllatest.New(t)
	serveDatacenters(srv, aws(30, "AWS_US_EAST_1"))
	c := srv.Client(t)

	name, err := privateconn.DatacenterName(context.Background(), c, 3, 30)
	require.NoError(t, err)
	require.Equal(t, "AWS_US_EAST_1", name)

	_, err = privateconn.DatacenterName(context.Background(), c, 3, 99)
	require.EqualError(t, err, "datacenter ID 99 of cluster 3 is not ACTIVE yet; retry the import when it is")

	failing := scyllatest.New(t)
	failing.Error(http.MethodGet, dcsPath, "000002")

	_, err = privateconn.DatacenterName(context.Background(), failing.Client(t), 3, 30)
	require.ErrorContains(t, err, "cannot list the datacenters of cluster 3: ")
	require.Equal(t, "000002", scylla.APICode(err))
}
