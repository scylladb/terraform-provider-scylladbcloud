package vpcpeering

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/go-cty/cty/msgpack"
	"github.com/hashicorp/terraform-plugin-go/tfprotov5"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

const (
	testCloudAWS = 1
	testCloudGCP = 2

	testResourceType = "scylladbcloud_vpc_peering"

	// testAPICIDR is the CIDR block of the peering in the fake API.
	testAPICIDR = "192.168.0.0/16"
)

// newTestClient returns a client of the fake API at srv. AWS deploys clusters
// only in us-east-1 and GCP only in us-central1.
func newTestClient(t *testing.T, srv *httptest.Server) *scylla.Client {
	t.Helper()

	endpoint, err := url.Parse(srv.URL)
	require.NoError(t, err)

	return &scylla.Client{
		Endpoint:   endpoint,
		Headers:    make(http.Header),
		HTTPClient: srv.Client(),
		Retry:      retrier.New(nil, nil),
		RetryOnce:  retrier.New(nil, nil),
		AccountID:  7,
		Meta: &scylla.Cloudmeta{
			CloudProviders: []scylla.CloudProvider{
				{
					CloudProvider: &model.CloudProvider{ID: testCloudAWS, Name: "AWS"},
					CloudProviderRegions: &model.CloudProviderRegions{
						Regions: []model.CloudProviderRegion{{ID: 1, ExternalID: "us-east-1"}},
					},
				},
				{
					CloudProvider: &model.CloudProvider{ID: testCloudGCP, Name: "GCP"},
					CloudProviderRegions: &model.CloudProviderRegions{
						Regions: []model.CloudProviderRegion{{ID: 40, ExternalID: "us-central1"}},
					},
				},
			},
			GCPBlocks: map[string]string{
				"us-central1":  "10.128.0.0/20",
				"us-east1":     "10.142.0.0/20",
				"europe-west1": "10.132.0.0/20",
			},
		},
	}
}

func TestResourceVPCPeeringCreate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		cloud int
		// datacenter is DC1 when empty.
		datacenter string
		region     string
		cidrs      []any
		// wantSent holds the region and CIDR fields of the create request,
		// a missing key means the field was not sent.
		wantSent map[string]any
		wantErr  string
	}{
		{
			name:     "AWS deployment region sends its name and ID",
			cloud:    testCloudAWS,
			region:   "us-east-1",
			cidrs:    []any{"192.168.0.0/16"},
			wantSent: map[string]any{"region": "us-east-1", "regionId": float64(1), "cidrBlock": "192.168.0.0/16"},
		},
		{
			name:     "AWS deployment region in uppercase",
			cloud:    testCloudAWS,
			region:   "US-EAST-1",
			cidrs:    []any{"192.168.0.0/16"},
			wantSent: map[string]any{"region": "us-east-1", "regionId": float64(1), "cidrBlock": "192.168.0.0/16"},
		},
		{
			name:     "AWS region without clusters sends its name only",
			cloud:    testCloudAWS,
			region:   "eu-central-2",
			cidrs:    []any{"192.168.0.0/16"},
			wantSent: map[string]any{"region": "eu-central-2", "cidrBlock": "192.168.0.0/16"},
		},
		{
			name:     "AWS region without clusters in uppercase",
			cloud:    testCloudAWS,
			region:   "EU-CENTRAL-2",
			cidrs:    []any{"192.168.0.0/16"},
			wantSent: map[string]any{"region": "eu-central-2", "cidrBlock": "192.168.0.0/16"},
		},
		{
			name:    "AWS requires CIDR blocks",
			cloud:   testCloudAWS,
			region:  "us-east-1",
			wantErr: `"peer_cidr_blocks" is required for "AWS" cloud` + "\n\n" + diagerr.Configure,
		},
		{
			name:     "GCP sends no region",
			cloud:    testCloudGCP,
			region:   "us-central1",
			cidrs:    []any{"10.10.0.0/16"},
			wantSent: map[string]any{"cidrBlock": "10.10.0.0/16"},
		},
		{
			name:     "GCP region without a default CIDR block takes explicit CIDR blocks",
			cloud:    testCloudGCP,
			region:   "nowhere-west1",
			cidrs:    []any{"10.10.0.0/16"},
			wantSent: map[string]any{"cidrBlock": "10.10.0.0/16"},
		},
		{
			// The provider used to reject a list that starts with the default.
			name:     "GCP CIDR blocks may start with the default one",
			cloud:    testCloudGCP,
			region:   "us-central1",
			cidrs:    []any{"10.128.0.0/20", "10.10.0.0/16"},
			wantSent: map[string]any{"cidrBlock": "10.128.0.0/20,10.10.0.0/16"},
		},
		{
			name:     "GCP default CIDR block of a region without clusters",
			cloud:    testCloudGCP,
			region:   "europe-west1",
			wantSent: map[string]any{"cidrBlock": "10.132.0.0/20"},
		},
		{
			name:     "GCP default CIDR block of a region in uppercase",
			cloud:    testCloudGCP,
			region:   "US-CENTRAL1",
			wantSent: map[string]any{"cidrBlock": "10.128.0.0/20"},
		},
		{
			name:   "GCP region without a default CIDR block needs explicit CIDR blocks",
			cloud:  testCloudGCP,
			region: "nowhere-west1",
			wantErr: `"peer_cidr_blocks" is required: the provider has no default CIDR block for "nowhere-west1"` +
				"\n\n" + diagerr.Configure,
		},
		{
			name:       "unknown datacenter",
			cloud:      testCloudAWS,
			datacenter: "DC2",
			region:     "us-east-1",
			cidrs:      []any{"192.168.0.0/16"},
			wantErr:    "unknown datacenter \"DC2\" for cluster 42, expected one of: DC1\n\n" + diagerr.Configure,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var sent map[string]any

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /account/7/cluster/42/dcs":
					_, _ = fmt.Fprintf(w, `{"data":{"dataCenters":[{"id":5,"Name":"DC1","CloudProviderID":%d}]}}`, tt.cloud)
				case "POST /account/7/cluster/42/network/vpc/peer":
					if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
						t.Errorf("decode create request: %v", err)
					}
					_, _ = w.Write([]byte(`{"data":{"id":9,"externalId":"pcx-1"}}`))
				case "GET /account/7/cluster/42/network/vpc/peer/9":
					_, _ = w.Write([]byte(`{"data":{"id":9,"externalId":"pcx-1"}}`))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()

			raw := map[string]any{
				"cluster_id":      42,
				"datacenter":      cmp.Or(tt.datacenter, "DC1"),
				"peer_vpc_id":     "vpc-1",
				"peer_region":     tt.region,
				"peer_account_id": "123",
				"allow_cql":       true,
			}
			if tt.cidrs != nil {
				raw["peer_cidr_blocks"] = tt.cidrs
			}
			d := schema.TestResourceDataRaw(t, ResourceVPCPeering().Schema, raw)

			diags := resourceVPCPeeringCreate(context.Background(), d, newTestClient(t, srv))

			if tt.wantErr != "" {
				require.True(t, diags.HasError())
				require.Equal(t, "Cannot create a VPC peering for cluster 42", diags[0].Summary)
				require.Equal(t, tt.wantErr, diags[0].Detail)
				require.Nil(t, sent, "nothing should be created")
				return
			}

			require.False(t, diags.HasError(), "diags: %v", diags)
			require.Equal(t, "pcx-1", d.Id())

			got := make(map[string]any)
			for _, key := range []string{"region", "regionId", "cidrBlock"} {
				if v, ok := sent[key]; ok {
					got[key] = v
				}
			}
			require.Equal(t, tt.wantSent, got)

			// The state has the CIDR blocks that were sent, as a list. A GCP
			// default is one CIDR block.
			wantCIDRs := tt.cidrs
			if wantCIDRs == nil {
				wantCIDRs = []any{tt.wantSent["cidrBlock"]}
			}
			require.Equal(t, wantCIDRs, d.Get("peer_cidr_blocks"))
		})
	}
}

func TestResourceVPCPeeringCreateAPIError(t *testing.T) {
	t.Parallel()

	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /account/7/cluster/42/dcs":
			_, _ = fmt.Fprintf(w, `{"data":{"dataCenters":[{"id":5,"Name":"DC1","CloudProviderID":%d}]}}`, testCloudAWS)
		case "POST /account/7/cluster/42/network/vpc/peer":
			posts.Add(1)
			_, _ = w.Write([]byte(`{"error":"041103"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	d := schema.TestResourceDataRaw(t, ResourceVPCPeering().Schema, map[string]any{
		"cluster_id":       42,
		"datacenter":       "DC1",
		"peer_vpc_id":      "vpc-1",
		"peer_region":      "us-east-1",
		"peer_account_id":  "123",
		"peer_cidr_blocks": []any{"192.168.0.0/16"},
	})

	diags := resourceVPCPeeringCreate(context.Background(), d, newTestClient(t, srv))

	require.True(t, diags.HasError())
	require.Equal(t, "Cannot create a VPC peering for cluster 42", diags[0].Summary)
	require.Contains(t, diags[0].Detail, "API error 041103: ")
	require.Empty(t, d.Id())
	require.Equal(t, int32(1), posts.Load())
}

func TestResourceVPCPeeringRead(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		cloud int
		// regionFields are the region fields of the peering in the API
		// response.
		regionFields string
		// prevRegion is peer_region before the read, empty for an import.
		prevRegion string
		wantRegion string
	}{
		{
			// The ID is of us-east-1, so the case fails if the ID wins.
			name:         "region name wins over the region ID",
			cloud:        testCloudAWS,
			regionFields: `"region":"eu-central-2","regionId":1`,
			prevRegion:   "EU-CENTRAL-2",
			wantRegion:   "eu-central-2",
		},
		{
			name:         "import of an AWS region without clusters",
			cloud:        testCloudAWS,
			regionFields: `"region":"eu-central-2"`,
			wantRegion:   "eu-central-2",
		},
		{
			name:         "API that returns the region ID only",
			cloud:        testCloudAWS,
			regionFields: `"regionId":1`,
			wantRegion:   "us-east-1",
		},
		{
			name:       "GCP keeps the configured region",
			cloud:      testCloudGCP,
			prevRegion: "europe-west1",
			wantRegion: "europe-west1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newReadAPI(t, tt.cloud, tt.regionFields)

			raw := map[string]any{}
			if tt.prevRegion != "" {
				// The CIDR blocks are not the ones of the API, so the read
				// must replace them.
				raw["peer_region"] = tt.prevRegion
				raw["peer_cidr_blocks"] = []any{"10.0.0.0/8"}
			}
			d := schema.TestResourceDataRaw(t, ResourceVPCPeering().Schema, raw)
			d.SetId("pcx-1")

			diags := resourceVPCPeeringRead(context.Background(), d, newTestClient(t, srv))

			require.False(t, diags.HasError(), "diags: %v", diags)
			require.Equal(t, "pcx-1", d.Id())
			require.Equal(t, tt.wantRegion, d.Get("peer_region"))
			require.Equal(t, []any{testAPICIDR}, d.Get("peer_cidr_blocks"))
		})
	}
}

// newReadAPI returns a fake API with cluster 42 of cloud and its peering
// pcx-1, with regionFields in the peering.
func newReadAPI(t *testing.T, cloud int, regionFields string) *httptest.Server {
	t.Helper()

	peering := fmt.Sprintf(`{"id":9,"externalId":"pcx-1","vpcId":"vpc-1","cidrList":[%q]`, testAPICIDR)
	if regionFields != "" {
		peering += "," + regionFields
	}
	peering += "}"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /account/7/clusters":
			_, _ = w.Write([]byte(`{"data":{"clusters":[{"id":42,"dcCount":1}]}}`))
		case "GET /account/7/cluster/42":
			_, _ = fmt.Fprintf(w, `{"data":{"cluster":{"id":42,"cloudProviderId":%d,"dc":{"id":5,"Name":"DC1"},`+
				`"dataCenters":[{"id":5,"Name":"DC1"}],"vpcPeeringList":[%s]}}}`, cloud, peering)
		case "GET /account/7/cluster/42/dc/5":
			_, _ = w.Write([]byte(`{"data":{"id":5,"Name":"DC1"}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

// testProviderServer returns the provider server that Terraform talks to,
// with the peering resource only.
func testProviderServer(client *scylla.Client) tfprotov5.ProviderServer {
	p := &schema.Provider{
		ResourcesMap: map[string]*schema.Resource{testResourceType: ResourceVPCPeering()},
	}
	p.SetMeta(client)

	return schema.NewGRPCProviderServer(p)
}

// newNoAPI returns a fake API that fails the test on any request.
func newNoAPI(t *testing.T) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)

	return srv
}

func peeringType() cty.Type {
	return ResourceVPCPeering().CoreConfigSchema().ImpliedType()
}

// testPeering returns a peering object with attrs, and null for the other
// attributes.
func testPeering(attrs map[string]cty.Value) cty.Value {
	all := make(map[string]cty.Value)
	for name, typ := range peeringType().AttributeTypes() {
		all[name] = cty.NullVal(typ)
	}
	maps.Copy(all, attrs)

	return cty.ObjectVal(all)
}

// testConfig returns the configuration of a peering in region. A null cidrs
// is a configuration without peer_cidr_blocks: Terraform sends the same null
// for an omitted argument and for an explicit null.
func testConfig(region, cidrs cty.Value) map[string]cty.Value {
	return map[string]cty.Value{
		"cluster_id":       cty.NumberIntVal(42),
		"datacenter":       cty.StringVal("DC1"),
		"peer_vpc_id":      cty.StringVal("vpc-1"),
		"peer_cidr_blocks": cidrs,
		"peer_region":      region,
		"peer_account_id":  cty.StringVal("123"),
		"allow_cql":        cty.True,
	}
}

// testState returns the state of a peering in region with cidrs.
func testState(region string, cidrs ...string) map[string]cty.Value {
	attrs := testConfig(cty.StringVal(region), cidrList(cidrs...))
	attrs["id"] = cty.StringVal("pcx-1")
	attrs["vpc_peering_id"] = cty.NumberIntVal(9)
	attrs["connection_id"] = cty.StringVal("pcx-1")
	attrs["network_link"] = cty.StringVal("")

	return attrs
}

func cidrList(cidrs ...string) cty.Value {
	values := make([]cty.Value, len(cidrs))
	for i, cidr := range cidrs {
		values[i] = cty.StringVal(cidr)
	}

	return cty.ListVal(values)
}

// with returns a copy of attrs with name set to v.
func with(attrs map[string]cty.Value, name string, v cty.Value) map[string]cty.Value {
	out := maps.Clone(attrs)
	out[name] = v

	return out
}

func encode(t *testing.T, v cty.Value) *tfprotov5.DynamicValue {
	t.Helper()

	b, err := msgpack.Marshal(v, peeringType())
	require.NoError(t, err)

	return &tfprotov5.DynamicValue{MsgPack: b}
}

func decode(t *testing.T, v *tfprotov5.DynamicValue) cty.Value {
	t.Helper()

	got, err := msgpack.Unmarshal(v.MsgPack, peeringType())
	require.NoError(t, err)

	return got
}

// proposedNewState merges prior into config as Terraform does for this flat
// schema: a computed attribute that the configuration does not set keeps its
// prior value.
func proposedNewState(prior, config cty.Value) cty.Value {
	if prior.IsNull() {
		return config
	}

	attrs := config.AsValueMap()
	for name, attr := range ResourceVPCPeering().CoreConfigSchema().Attributes {
		if attr.Computed && attrs[name].IsNull() {
			attrs[name] = prior.GetAttr(name)
		}
	}

	return cty.ObjectVal(attrs)
}

// newDatacentersAPI returns a fake API with the datacenters of clusters 42
// and 43 on cloud, and the number of requests for them. It also has the
// ACTIVE peering 9 of cluster 42.
func newDatacentersAPI(t *testing.T, cloud int) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	var lookups atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /account/7/cluster/42/dcs", "GET /account/7/cluster/43/dcs":
			lookups.Add(1)
			_, _ = fmt.Fprintf(w, `{"data":{"dataCenters":[{"id":5,"Name":"DC1","CloudProviderID":%d}]}}`, cloud)
		case "GET /account/7/cluster/42/network/vpc/peer/9":
			_, _ = w.Write([]byte(`{"data":{"id":9,"externalId":"pcx-1","status":"ACTIVE"}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)

	return srv, &lookups
}

// planPeering plans the peering of a cluster on cloud through the provider
// server as Terraform does, and counts the reads of its datacenters. A
// replacement is planned again from a null prior, as Terraform plans the new
// object, and so is forceReplace, as terraform plan -replace does.
func planPeering(t *testing.T, cloud int, prior, config cty.Value, forceReplace bool) (planned cty.Value, replace bool, lookups int, diags []*tfprotov5.Diagnostic) {
	t.Helper()

	srv, count := newDatacentersAPI(t, cloud)
	server := testProviderServer(newTestClient(t, srv))

	plan := func(prior cty.Value) *tfprotov5.PlanResourceChangeResponse {
		resp, err := server.PlanResourceChange(context.Background(), &tfprotov5.PlanResourceChangeRequest{
			TypeName:         testResourceType,
			PriorState:       encode(t, prior),
			ProposedNewState: encode(t, proposedNewState(prior, config)),
			Config:           encode(t, config),
		})
		require.NoError(t, err)

		return resp
	}

	resp := plan(prior)
	if len(resp.Diagnostics) > 0 {
		return cty.NilVal, false, int(count.Load()), resp.Diagnostics
	}

	replace = !prior.IsNull() && (len(resp.RequiresReplace) > 0 || forceReplace)
	if replace {
		resp = plan(cty.NullVal(peeringType()))
		if len(resp.Diagnostics) > 0 {
			return cty.NilVal, true, int(count.Load()), resp.Diagnostics
		}
	}

	return decode(t, resp.PlannedState), replace, int(count.Load()), nil
}

func TestResourceVPCPeeringWarnsWithoutCIDRs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		cidrs cty.Value
		want  bool
	}{
		{name: "not set", cidrs: cty.NullVal(cty.List(cty.String)), want: true},
		{name: "set", cidrs: cidrList("10.50.0.0/16")},
		{name: "known only at apply time", cidrs: cty.UnknownVal(cty.List(cty.String))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			config := testPeering(testConfig(cty.StringVal("us-central1"), tt.cidrs))
			resp, err := testProviderServer(nil).ValidateResourceTypeConfig(context.Background(), &tfprotov5.ValidateResourceTypeConfigRequest{
				TypeName: testResourceType,
				Config:   encode(t, config),
			})
			require.NoError(t, err)

			if !tt.want {
				require.Empty(t, resp.Diagnostics)
				return
			}
			require.Len(t, resp.Diagnostics, 1)
			require.Equal(t, tfprotov5.DiagnosticSeverityWarning, resp.Diagnostics[0].Severity)
			require.Contains(t, resp.Diagnostics[0].Summary, "peer_cidr_blocks")
		})
	}
}

func TestResourceVPCPeeringPlan(t *testing.T) {
	t.Parallel()

	var (
		noCIDRs   = cty.NullVal(cty.List(cty.String))
		gcpState  = testState("us-central1", "10.128.0.0/20")
		gcpConfig = testConfig(cty.StringVal("us-central1"), noCIDRs)
		awsState  = testState("us-east-1", "192.168.0.0/16")
		awsConfig = testConfig(cty.StringVal("us-east-1"), cidrList("192.168.0.0/16"))

		unknownRegionErr  = `"peer_cidr_blocks" is required when "peer_region" is known only at apply time`
		unknownClusterErr = `"peer_cidr_blocks" is required when "cluster_id" is known only at apply time`
	)

	tests := []struct {
		name string
		// cloud is the cloud of the clusters, GCP when 0.
		cloud int
		// prior is nil for a new peering.
		prior  map[string]cty.Value
		config map[string]cty.Value
		// forceReplace replaces the peering as terraform plan -replace does.
		forceReplace bool
		wantReplace  bool
		// wantUpdate is a change in place.
		wantUpdate bool
		wantCIDRs  cty.Value
		wantErr    string
		// wantLookups is the number of reads of the cluster datacenters.
		wantLookups int
	}{
		{
			// The bug this plan fixes: the read stores the default, which
			// the configuration does not set. An unchanged peering is not
			// checked against the API.
			name:      "GCP default CIDR block not set in the configuration",
			prior:     gcpState,
			config:    gcpConfig,
			wantCIDRs: cidrList("10.128.0.0/20"),
		},
		{
			name:      "GCP default CIDR block with the region in uppercase",
			prior:     gcpState,
			config:    with(gcpConfig, "peer_region", cty.StringVal("US-CENTRAL1")),
			wantCIDRs: cidrList("10.128.0.0/20"),
		},
		{
			name:        "custom GCP CIDR blocks removed from the configuration",
			prior:       testState("us-central1", "10.10.0.0/16"),
			config:      gcpConfig,
			wantUpdate:  true,
			wantCIDRs:   cidrList("10.128.0.0/20"),
			wantLookups: 1,
		},
		{
			name:    "AWS CIDR blocks removed from the configuration",
			prior:   awsState,
			config:  with(awsConfig, "peer_cidr_blocks", noCIDRs),
			wantErr: `"peer_cidr_blocks" is required: the provider has no default CIDR block for "us-east-1"`,
		},
		{
			name:    "GCP CIDR blocks removed in a region without a default",
			prior:   testState("nowhere-west1", "10.10.0.0/16"),
			config:  testConfig(cty.StringVal("nowhere-west1"), noCIDRs),
			wantErr: `"peer_cidr_blocks" is required: the provider has no default CIDR block for "nowhere-west1"`,
		},
		{
			// The new peering must not keep the default of the old region.
			// The plan of the old peering and the plan of the new one check
			// the new default.
			name:        "GCP region change without CIDR blocks",
			prior:       gcpState,
			config:      with(gcpConfig, "peer_region", cty.StringVal("europe-west1")),
			wantReplace: true,
			wantCIDRs:   cidrList("10.132.0.0/20"),
			wantLookups: 2,
		},
		{
			name:        "GCP region change with CIDR blocks",
			prior:       testState("us-central1", "10.10.0.0/16"),
			config:      testConfig(cty.StringVal("europe-west1"), cidrList("10.10.0.0/16")),
			wantReplace: true,
			wantCIDRs:   cidrList("10.10.0.0/16"),
		},
		{
			name:      "same CIDR blocks",
			prior:     awsState,
			config:    awsConfig,
			wantCIDRs: cidrList("192.168.0.0/16"),
		},
		{
			name:       "other CIDR blocks",
			prior:      awsState,
			config:     with(awsConfig, "peer_cidr_blocks", cidrList("192.168.1.0/24")),
			wantUpdate: true,
			wantCIDRs:  cidrList("192.168.1.0/24"),
		},
		{
			name:      "same CIDR blocks in another order",
			prior:     testState("us-east-1", "192.168.0.0/16", "10.1.0.0/16"),
			config:    with(awsConfig, "peer_cidr_blocks", cidrList("10.1.0.0/16", "192.168.0.0/16")),
			wantCIDRs: cidrList("192.168.0.0/16", "10.1.0.0/16"),
		},
		{
			name:      "same CIDR blocks in another order without allow_cql",
			prior:     with(testState("us-east-1", "192.168.0.0/16", "10.1.0.0/16"), "allow_cql", cty.False),
			config:    with(with(awsConfig, "allow_cql", cty.False), "peer_cidr_blocks", cidrList("10.1.0.0/16", "192.168.0.0/16")),
			wantCIDRs: cidrList("192.168.0.0/16", "10.1.0.0/16"),
		},
		{
			// An update would allow CQL traffic from the new CIDR blocks.
			name:        "other CIDR blocks without allow_cql",
			prior:       with(awsState, "allow_cql", cty.False),
			config:      with(with(awsConfig, "allow_cql", cty.False), "peer_cidr_blocks", cidrList("192.168.1.0/24")),
			wantReplace: true,
			wantCIDRs:   cidrList("192.168.1.0/24"),
		},
		{
			// The update to the default must not put a GCP range on an AWS
			// peering, as no replacement plans a new peering.
			name:        "custom CIDR blocks removed on an AWS cluster",
			cloud:       testCloudAWS,
			prior:       testState("us-central1", "10.10.0.0/16"),
			config:      gcpConfig,
			wantErr:     `"peer_cidr_blocks" is required: cluster 42 is on AWS`,
			wantLookups: 1,
		},
		{
			// An explicit unknown list stays unknown, it takes neither the
			// default nor the prior CIDR blocks.
			name:       "CIDR blocks known after apply",
			prior:      gcpState,
			config:     with(gcpConfig, "peer_cidr_blocks", cty.UnknownVal(cty.List(cty.String))),
			wantUpdate: true,
			wantCIDRs:  cty.UnknownVal(cty.List(cty.String)),
		},
		{
			name:        "region and CIDR blocks known after apply",
			prior:       gcpState,
			config:      testConfig(cty.UnknownVal(cty.String), cty.UnknownVal(cty.List(cty.String))),
			wantReplace: true,
			wantCIDRs:   cty.UnknownVal(cty.List(cty.String)),
		},
		{
			// The unknown region replaces the peering, and the create
			// would fail after the delete.
			name:    "AWS CIDR blocks removed in a region known after apply",
			prior:   awsState,
			config:  testConfig(cty.UnknownVal(cty.String), noCIDRs),
			wantErr: unknownRegionErr,
		},
		{
			name:      "AWS region in uppercase",
			prior:     awsState,
			config:    with(awsConfig, "peer_region", cty.StringVal("US-EAST-1")),
			wantCIDRs: cidrList("192.168.0.0/16"),
		},
		{
			name:      "AWS region without clusters in uppercase",
			prior:     testState("eu-central-2", "192.168.0.0/16"),
			config:    with(awsConfig, "peer_region", cty.StringVal("EU-CENTRAL-2")),
			wantCIDRs: cidrList("192.168.0.0/16"),
		},
		{
			name:        "other AWS region",
			prior:       awsState,
			config:      with(awsConfig, "peer_region", cty.StringVal("eu-central-2")),
			wantReplace: true,
			wantCIDRs:   cidrList("192.168.0.0/16"),
		},
		{
			name:        "other cluster",
			prior:       awsState,
			config:      with(awsConfig, "cluster_id", cty.NumberIntVal(43)),
			wantReplace: true,
			wantCIDRs:   cidrList("192.168.0.0/16"),
		},
		{
			name:         "forced replacement keeps the CIDR blocks",
			prior:        awsState,
			config:       awsConfig,
			forceReplace: true,
			wantReplace:  true,
			wantCIDRs:    cidrList("192.168.0.0/16"),
		},
		{
			name:         "forced replacement plans the GCP default CIDR block",
			prior:        gcpState,
			config:       gcpConfig,
			forceReplace: true,
			wantReplace:  true,
			wantCIDRs:    cidrList("10.128.0.0/20"),
			wantLookups:  1,
		},
		{
			name:        "new GCP peering without CIDR blocks",
			config:      gcpConfig,
			wantCIDRs:   cidrList("10.128.0.0/20"),
			wantLookups: 1,
		},
		{
			name:    "new AWS peering without CIDR blocks",
			config:  with(awsConfig, "peer_cidr_blocks", noCIDRs),
			wantErr: `"peer_cidr_blocks" is required: the provider has no default CIDR block for "us-east-1"`,
		},
		{
			name:      "new peering with CIDR blocks known after apply",
			config:    with(gcpConfig, "peer_cidr_blocks", cty.UnknownVal(cty.List(cty.String))),
			wantCIDRs: cty.UnknownVal(cty.List(cty.String)),
		},
		{
			name:      "new peering with a CIDR block known after apply",
			config:    with(gcpConfig, "peer_cidr_blocks", cty.ListVal([]cty.Value{cty.UnknownVal(cty.String)})),
			wantCIDRs: cty.ListVal([]cty.Value{cty.UnknownVal(cty.String)}),
		},
		{
			name:    "new peering in a region known after apply without CIDR blocks",
			config:  with(gcpConfig, "peer_region", cty.UnknownVal(cty.String)),
			wantErr: unknownRegionErr,
		},
		{
			// A GCP region name with an AWS peering: the plan must not
			// replace it with one on a GCP range, which AWS rejects.
			name:        "AWS CIDR blocks removed and a GCP region name",
			cloud:       testCloudAWS,
			prior:       awsState,
			config:      testConfig(cty.StringVal("us-east1"), noCIDRs),
			wantErr:     `"peer_cidr_blocks" is required: cluster 42 is on AWS`,
			wantLookups: 1,
		},
		{
			name:        "new AWS peering with a GCP region name without CIDR blocks",
			cloud:       testCloudAWS,
			config:      testConfig(cty.StringVal("us-east1"), noCIDRs),
			wantErr:     `"peer_cidr_blocks" is required: cluster 42 is on AWS`,
			wantLookups: 1,
		},
		{
			// A data source can read the ID of the same cluster only at
			// apply time, so the cloud is unknown and nothing is read.
			name:    "AWS CIDR blocks removed with a cluster known after apply",
			cloud:   testCloudAWS,
			prior:   awsState,
			config:  with(testConfig(cty.StringVal("us-east1"), noCIDRs), "cluster_id", cty.UnknownVal(cty.Number)),
			wantErr: unknownClusterErr,
		},
		{
			name:    "new GCP peering on a cluster known after apply without CIDR blocks",
			config:  with(gcpConfig, "cluster_id", cty.UnknownVal(cty.Number)),
			wantErr: unknownClusterErr,
		},
		{
			name:      "new GCP peering on a cluster known after apply with CIDR blocks",
			config:    with(testConfig(cty.StringVal("us-central1"), cidrList("10.128.0.0/20")), "cluster_id", cty.UnknownVal(cty.Number)),
			wantCIDRs: cidrList("10.128.0.0/20"),
		},
		{
			// The plan must not delete the peering for a create that fails.
			name:        "GCP datacenter typo without CIDR blocks",
			prior:       gcpState,
			config:      with(gcpConfig, "datacenter", cty.StringVal("DC2")),
			wantErr:     `unable to find "DC2" datacenter`,
			wantLookups: 1,
		},
		{
			// Explicit CIDR blocks need no lookup, so only the create
			// reports the typo.
			name:        "GCP datacenter typo with CIDR blocks",
			prior:       testState("us-central1", "10.10.0.0/16"),
			config:      with(testConfig(cty.StringVal("us-central1"), cidrList("10.10.0.0/16")), "datacenter", cty.StringVal("DC2")),
			wantReplace: true,
			wantCIDRs:   cidrList("10.10.0.0/16"),
		},
		{
			// The create finds the datacenter in any letter case too.
			name:        "new GCP peering with the datacenter in lowercase",
			config:      with(gcpConfig, "datacenter", cty.StringVal("dc1")),
			wantCIDRs:   cidrList("10.128.0.0/20"),
			wantLookups: 1,
		},
		{
			// The cloud comes from any datacenter, and the create checks
			// the name.
			name:        "new GCP peering with a datacenter known after apply",
			config:      with(gcpConfig, "datacenter", cty.UnknownVal(cty.String)),
			wantCIDRs:   cidrList("10.128.0.0/20"),
			wantLookups: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			prior := cty.NullVal(peeringType())
			if tt.prior != nil {
				prior = testPeering(tt.prior)
			}

			cloud := cmp.Or(tt.cloud, testCloudGCP)
			planned, replace, lookups, diags := planPeering(t, cloud, prior, testPeering(tt.config), tt.forceReplace)
			require.Equal(t, tt.wantLookups, lookups, "datacenter reads")

			if tt.wantErr != "" {
				require.Len(t, diags, 1)
				require.Equal(t, tfprotov5.DiagnosticSeverityError, diags[0].Severity)
				require.Equal(t, tt.wantErr, diags[0].Summary)
				return
			}

			require.Empty(t, diags)
			require.Equal(t, tt.wantReplace, replace)

			got := planned.GetAttr("peer_cidr_blocks")
			require.True(t, tt.wantCIDRs.RawEquals(got), "peer_cidr_blocks: want %#v, got %#v", tt.wantCIDRs, got)

			// An existing peering that is not replaced changes only in its
			// CIDR blocks, and only in an update.
			if tt.prior != nil && !tt.wantReplace {
				want := prior
				if tt.wantUpdate {
					want = testPeering(with(tt.prior, "peer_cidr_blocks", tt.wantCIDRs))
				}
				require.True(t, want.RawEquals(planned), "unexpected change:\nwant    %#v\nplanned %#v", want, planned)
			}
		})
	}
}

// Peerings made before the API stored allow_cql, and peerings made without
// it, have false. A configuration without allow_cql must not replace them.
func TestResourceVPCPeeringPlanAllowCQLNotSet(t *testing.T) {
	t.Parallel()

	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			t.Parallel()
			state := testPeering(with(testState("us-east-1", "192.168.0.0/16"), "allow_cql", cty.BoolVal(allow)))
			config := testPeering(with(testConfig(cty.StringVal("us-east-1"), cidrList("192.168.0.0/16")), "allow_cql", cty.NullVal(cty.Bool)))

			planned, replace, _, diags := planPeering(t, testCloudAWS, state, config, false)

			require.Empty(t, diags)
			require.False(t, replace, "the plan replaces the peering")
			require.True(t, state.RawEquals(planned), "unexpected change:\nprior   %#v\nplanned %#v", state, planned)
		})
	}
}

// A new peering allows CQL if the configuration does not set allow_cql. The
// API takes an omitted flag as false, so the provider must send true.
func TestResourceVPCPeeringCreateAllowCQL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config map[string]any
		want   bool
	}{
		{name: "not set", want: true},
		{name: "true", config: map[string]any{"allow_cql": true}, want: true},
		{name: "false", config: map[string]any{"allow_cql": false}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var sent model.VPCPeeringRequest
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /account/7/cluster/42/dcs":
					_, _ = fmt.Fprintf(w, `{"data":{"dataCenters":[{"id":5,"Name":"DC1","CloudProviderID":%d}]}}`, testCloudAWS)
				case "POST /account/7/cluster/42/network/vpc/peer":
					if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
						t.Errorf("decode create request: %v", err)
					}
					_, _ = w.Write([]byte(`{"data":{"id":9,"externalId":"pcx-1"}}`))
				case "GET /account/7/cluster/42/network/vpc/peer/9":
					_, _ = w.Write([]byte(`{"data":{"id":9,"externalId":"pcx-1"}}`))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()
			config := map[string]any{
				"cluster_id":       42,
				"datacenter":       "DC1",
				"peer_vpc_id":      "vpc-1",
				"peer_region":      "us-east-1",
				"peer_account_id":  "123",
				"peer_cidr_blocks": []any{"192.168.0.0/16"},
			}
			maps.Copy(config, tt.config)

			_, diags := providertest.Apply(t, ResourceVPCPeering(), newTestClient(t, srv), nil, config)

			require.False(t, diags.HasError(), "diags: %v", diags)
			require.Equal(t, tt.want, sent.AllowCQL)
		})
	}
}

// TestResourceVPCPeeringRefresh refreshes through the provider server, which
// applies DiffSuppressOnRefresh.
func TestResourceVPCPeeringRefresh(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		stateRegion string
		apiRegion   string
		wantRegion  string
	}{
		{
			// The value of the configuration stays, so nothing that reads
			// it sees a change.
			name:        "region in another letter case",
			stateRegion: "US-EAST-1",
			apiRegion:   "us-east-1",
			wantRegion:  "US-EAST-1",
		},
		{
			name:        "other region",
			stateRegion: "us-east-1",
			apiRegion:   "eu-central-2",
			wantRegion:  "eu-central-2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newReadAPI(t, testCloudAWS, fmt.Sprintf(`"region":%q`, tt.apiRegion))
			server := testProviderServer(newTestClient(t, srv))

			resp, err := server.ReadResource(context.Background(), &tfprotov5.ReadResourceRequest{
				TypeName:     testResourceType,
				CurrentState: encode(t, testPeering(testState(tt.stateRegion, testAPICIDR))),
			})
			require.NoError(t, err)
			require.Empty(t, resp.Diagnostics)

			got := decode(t, resp.NewState).GetAttr("peer_region")
			require.Equal(t, cty.StringVal(tt.wantRegion), got)
		})
	}
}

// TestResourceVPCPeeringRefreshSharedPeering refreshes and plans a peering
// that clusters 42 and 43 both list, as the clusters of a shared network do.
// Cluster 44 lists no peering.
func TestResourceVPCPeeringRefreshSharedPeering(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// clusters is the cluster list of the API, in its order.
		clusters string
		// stateCluster is the cluster_id in the state, 43 when 0.
		stateCluster  int64
		configCluster int64
		wantReplace   bool
		wantErr       string
		// wantGone is true when the refresh removes the peering.
		wantGone bool
	}{
		{
			name:          "cluster of the state listed first",
			clusters:      `{"id":43,"dcCount":1},{"id":42,"dcCount":1}`,
			configCluster: 43,
		},
		{
			name:          "other cluster listed first",
			clusters:      `{"id":42,"dcCount":1},{"id":43,"dcCount":1}`,
			configCluster: 43,
		},
		{
			name:          "cluster_id changed in the configuration",
			clusters:      `{"id":42,"dcCount":1},{"id":43,"dcCount":1}`,
			configCluster: 42,
			wantReplace:   true,
		},
		{
			// The network outlives a deleted cluster while other clusters
			// use it, and so does the peering.
			name:     "cluster of the state gone while another cluster lists the peering",
			clusters: `{"id":42,"dcCount":1}`,
			wantErr:  "cluster 43 of the state does not list the peering, but cluster 42 lists it",
		},
		{
			name:         "cluster of the state without the peering while another cluster lists it",
			clusters:     `{"id":44,"dcCount":1},{"id":42,"dcCount":1}`,
			stateCluster: 44,
			wantErr:      "cluster 44 of the state does not list the peering, but cluster 42 lists it",
		},
		{
			name:     "cluster of the state gone and no cluster lists the peering",
			clusters: `{"id":44,"dcCount":1}`,
			wantGone: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := testProviderServer(newTestClient(t, newSharedPeeringAPI(t, tt.clusters)))

			stateCluster := cty.NumberIntVal(cmp.Or(tt.stateCluster, 43))
			state := with(testState("us-east-1", testAPICIDR), "cluster_id", stateCluster)
			resp, err := server.ReadResource(t.Context(), &tfprotov5.ReadResourceRequest{
				TypeName:     testResourceType,
				CurrentState: encode(t, testPeering(state)),
			})
			require.NoError(t, err)

			// On an error, Terraform keeps the state it had.
			if tt.wantErr != "" {
				require.Len(t, resp.Diagnostics, 1)
				require.Equal(t, `Cannot read VPC peering "pcx-1"`, resp.Diagnostics[0].Summary)
				require.Contains(t, resp.Diagnostics[0].Detail, tt.wantErr)
				return
			}
			require.Empty(t, resp.Diagnostics)

			refreshed := decode(t, resp.NewState)
			if tt.wantGone {
				require.True(t, refreshed.IsNull(), "the peering must be removed from the state")
				return
			}
			require.Equal(t, stateCluster, refreshed.GetAttr("cluster_id"))

			config := with(testConfig(cty.StringVal("us-east-1"), cidrList(testAPICIDR)), "cluster_id", cty.NumberIntVal(tt.configCluster))
			planned, replace, _, diags := planPeering(t, testCloudAWS, refreshed, testPeering(config), false)
			require.Empty(t, diags)
			require.Equal(t, tt.wantReplace, replace)

			if !tt.wantReplace {
				require.True(t, refreshed.RawEquals(planned), "unexpected change:\nrefreshed %#v\nplanned   %#v", refreshed, planned)
			}
		})
	}
}

// TestResourceVPCPeeringDatacenterCase refreshes and plans a peering whose
// datacenter differs from the API name in letter case only. The create finds
// the datacenter in any letter case, so only another name replaces the
// peering.
func TestResourceVPCPeeringDatacenterCase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		stateDC     string
		configDC    string
		wantStateDC string
		wantReplace bool
	}{
		{
			name:        "configuration in another letter case",
			stateDC:     "dc1",
			configDC:    "dc1",
			wantStateDC: "dc1",
		},
		{
			// A refresh of an earlier version stored the API name.
			name:        "state with the API name",
			stateDC:     "DC1",
			configDC:    "dc1",
			wantStateDC: "DC1",
		},
		{
			name:        "other datacenter",
			stateDC:     "dc1",
			configDC:    "DC2",
			wantStateDC: "dc1",
			wantReplace: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := testProviderServer(newTestClient(t, newSharedPeeringAPI(t, `{"id":42,"dcCount":1}`)))

			state := with(testState("us-east-1", testAPICIDR), "datacenter", cty.StringVal(tt.stateDC))
			resp, err := server.ReadResource(t.Context(), &tfprotov5.ReadResourceRequest{
				TypeName:     testResourceType,
				CurrentState: encode(t, testPeering(state)),
			})
			require.NoError(t, err)
			require.Empty(t, resp.Diagnostics)

			refreshed := decode(t, resp.NewState)
			require.Equal(t, cty.StringVal(tt.wantStateDC), refreshed.GetAttr("datacenter"))

			config := with(testConfig(cty.StringVal("us-east-1"), cidrList(testAPICIDR)), "datacenter", cty.StringVal(tt.configDC))
			planned, replace, _, diags := planPeering(t, testCloudAWS, refreshed, testPeering(config), false)
			require.Empty(t, diags)
			require.Equal(t, tt.wantReplace, replace)

			if !tt.wantReplace {
				require.True(t, refreshed.RawEquals(planned), "unexpected change:\nrefreshed %#v\nplanned   %#v", refreshed, planned)
			}
		})
	}
}

// newSharedPeeringAPI returns a fake API with AWS clusters 42 and 43 that
// both list peering pcx-1, and cluster 44 that lists none. clusters is the
// cluster list, in its order.
func newSharedPeeringAPI(t *testing.T, clusters string) *httptest.Server {
	t.Helper()

	peering := fmt.Sprintf(`{"id":9,"externalId":"pcx-1","vpcId":"vpc-1","ownerId":"123",`+
		`"cidrList":[%q],"region":"us-east-1","allowCql":true}`, testAPICIDR)

	writeCluster := func(w http.ResponseWriter, id int, peerings string) {
		_, _ = fmt.Fprintf(w, `{"data":{"cluster":{"id":%d,"cloudProviderId":%d,"dc":{"id":%d,"Name":"DC1"},`+
			`"dataCenters":[{"id":%d,"Name":"DC1"}],"vpcPeeringList":[%s]}}}`, id, testCloudAWS, id, id, peerings)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch req := r.Method + " " + r.URL.Path; req {
		case "GET /account/7/clusters":
			_, _ = fmt.Fprintf(w, `{"data":{"clusters":[%s]}}`, clusters)
		case "GET /account/7/cluster/42":
			writeCluster(w, 42, peering)
		case "GET /account/7/cluster/43":
			writeCluster(w, 43, peering)
		case "GET /account/7/cluster/44":
			writeCluster(w, 44, "")
		case "GET /account/7/cluster/42/dc/42", "GET /account/7/cluster/43/dc/43", "GET /account/7/cluster/44/dc/44":
			_, _ = w.Write([]byte(`{"data":{"Name":"DC1"}}`))
		default:
			t.Errorf("unexpected request %s", req)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

func TestResourceVPCPeeringImport(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		cloud        int
		regionFields string
		importID     string
		wantRegion   string
		wantErr      string
	}{
		{
			name:         "AWS peering by its connection ID",
			cloud:        testCloudAWS,
			regionFields: `"region":"eu-central-2"`,
			importID:     "pcx-1",
			wantRegion:   "eu-central-2",
		},
		{
			name:       "GCP peering with its region",
			cloud:      testCloudGCP,
			importID:   "pcx-1,us-west2",
			wantRegion: "us-west2",
		},
		{
			// The API returns no GCP region, so only the parser can trim it.
			name:       "GCP peering with spaces around its parts",
			cloud:      testCloudGCP,
			importID:   " pcx-1 , us-west2 ",
			wantRegion: "us-west2",
		},
		{
			name:     "GCP peering without its region",
			cloud:    testCloudGCP,
			importID: "pcx-1",
			wantErr:  `the API returns no region for VPC peering "pcx-1", import it as "pcx-1,<peer_region>"`,
		},
		{
			name:     "unknown connection ID",
			cloud:    testCloudGCP,
			importID: "pcx-2,us-west2",
			wantErr:  `VPC peering "pcx-2" not found`,
		},
		{
			name:     "empty region",
			importID: "pcx-1,",
			wantErr:  `invalid import ID "pcx-1,", use "<connection_id>" or "<connection_id>,<peer_region>"`,
		},
		{
			name:     "blank region",
			importID: "pcx-1,  ",
			wantErr:  `invalid import ID "pcx-1,  ", use "<connection_id>" or "<connection_id>,<peer_region>"`,
		},
		{
			name:     "empty connection ID",
			importID: ",us-west2",
			wantErr:  `invalid import ID ",us-west2", use "<connection_id>" or "<connection_id>,<peer_region>"`,
		},
		{
			name:     "extra field",
			importID: "pcx-1,us-west2,x",
			wantErr:  `invalid import ID "pcx-1,us-west2,x", use "<connection_id>" or "<connection_id>,<peer_region>"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := newNoAPI(t)
			if tt.cloud != 0 {
				srv = newReadAPI(t, tt.cloud, tt.regionFields)
			}

			d := schema.TestResourceDataRaw(t, ResourceVPCPeering().Schema, map[string]any{})
			d.SetId(tt.importID)

			got, err := resourceVPCPeeringImport(context.Background(), d, newTestClient(t, srv))

			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, "pcx-1", got[0].Id())
			require.Equal(t, tt.wantRegion, got[0].Get("peer_region"))
			require.Equal(t, []any{testAPICIDR}, got[0].Get("peer_cidr_blocks"))
		})
	}
}

func TestResourceVPCPeeringValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cidrs   cty.Value
		wantErr bool
	}{
		// Terraform sends a missing argument as null.
		{name: "CIDR blocks not set", cidrs: cty.NullVal(cty.List(cty.String))},
		{name: "CIDR blocks known after apply", cidrs: cty.UnknownVal(cty.List(cty.String))},
		{name: "CIDR blocks", cidrs: cty.ListVal([]cty.Value{cty.StringVal("192.168.0.0/16")})},
		{name: "empty CIDR block list", cidrs: cty.ListValEmpty(cty.String), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := ResourceVPCPeering()
			block := r.CoreConfigSchema()

			attrs := make(map[string]cty.Value)
			for name, typ := range block.ImpliedType().AttributeTypes() {
				attrs[name] = cty.NullVal(typ)
			}
			attrs["cluster_id"] = cty.NumberIntVal(42)
			attrs["datacenter"] = cty.StringVal("DC1")
			attrs["peer_vpc_id"] = cty.StringVal("vpc-1")
			attrs["peer_region"] = cty.StringVal("us-east-1")
			attrs["peer_account_id"] = cty.StringVal("123")
			attrs["peer_cidr_blocks"] = tt.cidrs

			diags := r.Validate(terraform.NewResourceConfigShimmed(cty.ObjectVal(attrs), block))

			if !tt.wantErr {
				require.Empty(t, diags)
				return
			}

			require.Len(t, diags, 1)
			require.Equal(t, "Not enough list items", diags[0].Summary)
			require.Equal(t, cty.GetAttrPath("peer_cidr_blocks"), diags[0].AttributePath)
		})
	}
}
