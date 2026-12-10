package scylla_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// The provider resolves the names in the configuration to API IDs with the
// metadata. A name must match in any letter case.
func TestCloudmeta(t *testing.T) {
	t.Parallel()
	meta := scyllatest.New(t).MetaClient(t).Meta

	aws := meta.ProviderByName("aws")
	require.NotNil(t, aws)
	require.Equal(t, scyllatest.AWSProviderID, aws.CloudProvider.ID)
	require.Equal(t, "GCP", meta.ProviderByID(scyllatest.GCPProviderID).CloudProvider.Name)
	require.Nil(t, meta.ProviderByName("azure"))
	require.Nil(t, meta.ProviderByID(3))

	require.Equal(t, scyllatest.AWSRegionID, aws.RegionByName("US-EAST-1").ID)
	require.Equal(t, scyllatest.AWSRegion, aws.RegionByID(scyllatest.AWSRegionID).ExternalID)
	require.Nil(t, aws.RegionByName(scyllatest.GCPRegion))
	require.Nil(t, aws.RegionByID(scyllatest.GCPRegionID))

	require.Equal(t, scyllatest.OtherVersionID, meta.VersionByName(scyllatest.OtherVersion).ID)
	require.Nil(t, meta.VersionByName("4.0"))

	require.Equal(t, "10.128.0.0/20", meta.GCPBlocks[scyllatest.GCPRegion])
}

func TestInstanceLookup(t *testing.T) {
	t.Parallel()
	var p scylla.CloudProvider
	instances := scyllatest.Instances

	require.Equal(t, scyllatest.InstanceID, p.InstanceByNameFromInstances("I4I.LARGE", instances).ID)
	require.Equal(t, scyllatest.LargeInstance, p.InstanceByIDFromInstances(scyllatest.LargeInstanceID, instances).ExternalID)
	require.Equal(t, scyllatest.InstanceID, p.InstanceByFamilyNameFromInstances("i4i", instances).ID)
	require.Equal(t, scyllatest.InstanceID,
		p.InstanceByNameAndDiskSizeFromInstances(scyllatest.InstanceType, scyllatest.InstanceDiskSize, instances).ID)
	require.Nil(t, p.InstanceByNameAndDiskSizeFromInstances(scyllatest.InstanceType, 937, instances))
	require.Nil(t, p.InstanceByNameFromInstances("i3.metal", instances))
	require.Nil(t, p.InstanceByIDFromInstances(12, instances))
	require.Nil(t, p.InstanceByFamilyNameFromInstances("i3", instances))
}

// The cluster response has no topology and an old scaling policy, so
// GetCluster takes both from the datacenter.
func TestGetClusterReadsDatacenter(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	cl := scyllatest.Cluster(3)
	old := &model.Scaling{InstanceFamilies: []string{"i3"}}
	cl.Datacenter.Scaling = old
	cl.Datacenters[0].Scaling = old
	srv.ServeCluster(cl)
	dc := *cl.Datacenter
	dc.Topology = &model.Topology{Racks: []model.Rack{{ZoneID: "use1-az1"}}}
	dc.Scaling = &model.Scaling{InstanceFamilies: []string{"i4i"}}
	srv.Reply(http.MethodGet, "/account/1/cluster/3/dc/30", dc)

	got, err := srv.Client(t).GetCluster(context.Background(), 3)

	require.NoError(t, err)
	for _, d := range []model.Datacenter{*got.Datacenter, got.Datacenters[0]} {
		require.Equal(t, dc.Topology, d.Topology)
		require.Equal(t, dc.Scaling, d.Scaling)
	}
	require.Equal(t, "enriched=true", srv.CallsTo(http.MethodGet, "/account/1/cluster/3")[0].Query)
}

func TestGetClusterMultiDatacenter(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	cl := scyllatest.Cluster(3)
	cl.Datacenters = append(cl.Datacenters, model.Datacenter{ID: 31})
	srv.ServeCluster(cl)

	_, err := srv.Client(t).GetCluster(context.Background(), 3)

	require.EqualError(t, err, "only single datacenter clusters are supported; got 2 datacenters")
}

// The connect endpoint can return empty addresses, see scylladb/siren-frontend#3112.
func TestConnectDropsEmptyAddresses(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, "/account/1/cluster/connect", model.ClusterConnectionInformation{
		Datacenters: []model.DatacenterConnection{{
			DNS:       []string{"", "node-0.example.com"},
			PrivateIP: []string{"10.0.0.1", ""},
			PublicIP:  []string{""},
		}},
	})

	got, err := srv.Client(t).Connect(context.Background(), 3)

	require.NoError(t, err)
	require.Equal(t, []string{"node-0.example.com"}, got.Datacenters[0].DNS)
	require.Equal(t, []string{"10.0.0.1"}, got.Datacenters[0].PrivateIP)
	require.Empty(t, got.Datacenters[0].PublicIP)
}

func TestAPIErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		reply    scyllatest.Response
		want     scylla.APIError
		text     string
		notFound bool
	}{
		{
			name:  "error code with a message",
			reply: scyllatest.Response{Error: "041201"},
			want: scylla.APIError{
				Code: "041201", StatusCode: http.StatusOK,
				Message: "Encryption must be enabled to retrieve cluster public certificate",
			},
			text: "API error 041201: Encryption must be enabled to retrieve cluster public certificate",
		},
		{
			name:  "error code without a message",
			reply: scyllatest.Response{Error: "999999"},
			want: scylla.APIError{
				Code: "999999", StatusCode: http.StatusOK,
				Message: "The provider has no message for this error code",
			},
			text: "API error 999999: The provider has no message for this error code",
		},
		{
			name:  "error text",
			reply: scyllatest.Response{Error: "CLUSTER_DELETED"},
			want:  scylla.APIError{Message: "CLUSTER_DELETED", StatusCode: http.StatusOK},
			text:  "API error: CLUSTER_DELETED",
		},
		{
			name:     "gateway status without an error",
			reply:    scyllatest.Response{Status: http.StatusNotFound},
			want:     scylla.APIError{Message: "Not Found", StatusCode: http.StatusNotFound},
			text:     "API error: Not Found",
			notFound: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodGet, "/account/1/cluster/3/certificate", tt.reply)

			_, err := srv.Client(t).GetClusterCertificate(context.Background(), 3)

			var apiErr *scylla.APIError
			require.True(t, errors.As(err, &apiErr), "%v", err)
			tt.want.Method = http.MethodGet
			tt.want.URL = srv.URL + "/account/1/cluster/3/certificate"
			require.Equal(t, tt.want, *apiErr)
			require.EqualError(t, err, tt.text)
			require.Equal(t, tt.notFound, scylla.IsNotFound(err))
		})
	}
}

// The API sends only the error code. The provider must show the message of
// a code that its API calls can get, such as 040758 of a cluster create.
func TestAPIErrorMessage(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Error(http.MethodPost, "/account/1/cluster", "040758")

	_, err := srv.Client(t).CreateCluster(context.Background(), &model.ClusterCreateRequest{ClusterName: "test"})

	var apiErr *scylla.APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "040758", apiErr.Code)
	require.Equal(t, "The ScyllaDB version does not support the selected instance type", apiErr.Message)
}
