package deployment

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func read(t *testing.T, srv *scyllatest.Server, r *schema.Resource, config map[string]any) (*schema.ResourceData, diag.Diagnostics) {
	t.Helper()
	c := srv.MetaClient(t)
	d := schema.TestResourceDataRaw(t, r.Schema, config)
	return d, r.ReadContext(t.Context(), d, c)
}

func TestReadNodeTypes(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)

	d, diags := read(t, srv, DataSourceNodeTypes(), map[string]any{"cloud": "aws", "region": scyllatest.AWSRegion})

	require.Empty(t, diags)
	calls := srv.CallsTo(http.MethodGet, fmt.Sprintf("/deployment/cloud-provider/%d/region/%d", scyllatest.AWSProviderID, scyllatest.AWSRegionID))
	require.Len(t, calls, 1)
	require.Equal(t, "target=NEW_CLUSTER", calls[0].Query)
	require.Equal(t, "AWS/us-east-1", d.Id())
	require.Equal(t, []any{
		map[string]any{"name": "i4i.large", "instance_family": "i4i", "disk_size_gb": 468, "vcpus": 2, "memory_mib": 16384},
		map[string]any{"name": "i4i.xlarge", "instance_family": "i4i", "disk_size_gb": 937, "vcpus": 4, "memory_mib": 32768},
	}, d.Get("node_types"))
}

func TestReadVectorSearchNodeTypes(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	path := fmt.Sprintf("/deployment/cloud-provider/%d/region/%d", scyllatest.AWSProviderID, scyllatest.AWSRegionID)
	srv.Reply(http.MethodGet, path, model.CloudProviderInstances{Instances: []model.CloudProviderInstance{
		{ExternalID: "t4g.medium", Family: "t4g", CPUCount: 2, Memory: 4096, FreeTier: true},
		{ExternalID: "r7g.large", Family: "r7g", CPUCount: 2, Memory: 16384},
	}})
	r := DataSourceVectorSearchNodeTypes()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]any{"cloud": "AWS", "region": scyllatest.AWSRegion})

	diags := r.ReadContext(t.Context(), d, c)

	require.Empty(t, diags)
	calls := srv.CallsTo(http.MethodGet, path)
	require.Len(t, calls, 1)
	require.Equal(t, "target=VECTOR_SEARCH", calls[0].Query)
	require.Equal(t, []any{
		map[string]any{"name": "t4g.medium", "instance_family": "t4g", "vcpus": 2, "memory_mib": 4096, "free_tier": true},
		map[string]any{"name": "r7g.large", "instance_family": "r7g", "vcpus": 2, "memory_mib": 16384, "free_tier": false},
	}, d.Get("node_types"))
}

func TestReadRegions(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)

	d, diags := read(t, srv, DataSourceRegions(), map[string]any{"cloud": "aws"})

	require.Empty(t, diags)
	require.Equal(t, "AWS", d.Id())
	require.Equal(t, []any{
		map[string]any{"name": "us-east-1", "full_name": "US East (N. Virginia)", "continent": "America"},
	}, d.Get("regions"))
}

func TestReadScyllaVersions(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)

	d, diags := read(t, srv, DataSourceScyllaVersions(), map[string]any{})

	require.Empty(t, diags)
	require.Equal(t, []any{scyllatest.DefaultVersion, scyllatest.OtherVersion}, d.Get("versions"))
	require.Equal(t, scyllatest.DefaultVersion, d.Get("default_version"))
}

func TestReadAvailabilityZones(t *testing.T) {
	t.Parallel()
	const scyllaAccountID, byoaID = 7, 42
	for _, tt := range []struct {
		name      string
		config    map[string]any
		accountID int64
		wantID    string
	}{
		{name: "ScyllaDB Cloud account", config: map[string]any{}, accountID: scyllaAccountID, wantID: "AWS/us-east-1"},
		{name: "BYOA account", config: map[string]any{"byoa_id": byoaID}, accountID: byoaID, wantID: "AWS/us-east-1/42"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Reply(http.MethodGet, "/account/1/cloud-account", []model.CloudAccount{
				{ID: 6, CloudProviderID: scyllatest.AWSProviderID, Owner: "Customer", State: "ACTIVE"},
				{ID: scyllaAccountID, CloudProviderID: scyllatest.AWSProviderID, Owner: "Scylla", State: "ACTIVE"},
			})
			srv.ServeZones(tt.accountID, "use1-az4", "use1-az1")
			tt.config["cloud"] = "AWS"
			tt.config["region"] = scyllatest.AWSRegion

			d, diags := read(t, srv, DataSourceAvailabilityZones(), tt.config)

			require.Empty(t, diags)
			require.Equal(t, []any{"use1-az1", "use1-az4"}, d.Get("zone_ids"))
			require.Equal(t, tt.wantID, d.Id())
		})
	}
}

func TestReadCloudAccounts(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, "/account/1/cloud-account", []map[string]any{
		{
			"id": 1003, "cloudProviderId": scyllatest.AWSProviderID, "owner": "Account", "state": "NEW",
			"properties": map[string]any{},
		},
		{
			"id": 1002, "cloudProviderId": scyllatest.GCPProviderID, "owner": "Account", "state": "ACTIVE",
			"properties": map[string]any{"awsAccountId": "my-project"},
		},
		{
			"id": 1001, "cloudProviderId": scyllatest.AWSProviderID, "owner": "Account", "state": "ACTIVE",
			"properties": map[string]any{"awsAccountId": "123456789012", "cloudRoleArn": "arn:aws:iam::123456789012:role/scylla"},
		},
		{"id": 1, "cloudProviderId": scyllatest.AWSProviderID, "owner": "Scylla", "state": "ACTIVE"},
	})

	d, diags := read(t, srv, DataSourceCloudAccounts(), map[string]any{})

	require.Empty(t, diags)
	require.Equal(t, "1", d.Id())
	require.Equal(t, []any{
		map[string]any{"byoa_id": 1001, "cloud": "AWS", "external_id": "123456789012", "status": "ACTIVE"},
		map[string]any{"byoa_id": 1002, "cloud": "GCP", "external_id": "my-project", "status": "ACTIVE"},
		map[string]any{"byoa_id": 1003, "cloud": "AWS", "external_id": "", "status": "NEW"},
	}, d.Get("cloud_accounts"))
}

func TestReadErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		r       *schema.Resource
		config  map[string]any
		wantErr string
	}{
		{
			name:   "unknown cloud",
			r:      DataSourceRegions(),
			config: map[string]any{"cloud": "AZURE"},
			wantErr: "Cannot read the regions of cloud AZURE\n" +
				`unrecognized value "AZURE" for "cloud" attribute` + "\n\n" + diagerr.Configure,
		},
		{
			name:   "unknown region",
			r:      DataSourceNodeTypes(),
			config: map[string]any{"cloud": "AWS", "region": "mars-1"},
			wantErr: "Cannot read the node types of region mars-1\n" +
				`unrecognized value "mars-1" for "region" attribute: the scylladbcloud_regions data source lists the regions of AWS` +
				"\n\n" + diagerr.Configure,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)

			_, diags := read(t, srv, tt.r, tt.config)

			require.Len(t, diags, 1)
			require.Equal(t, tt.wantErr, diags[0].Summary+"\n"+diags[0].Detail)
		})
	}
}
