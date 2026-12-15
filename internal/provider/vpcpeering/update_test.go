package vpcpeering

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const (
	fakeClusterPath = "/account/1/cluster/42"
	fakePeerPath    = fakeClusterPath + "/network/vpc/peer/9"
)

func TestUpdateVPCPeeringFields(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_vpc_peering", ResourceVPCPeering(), providertest.Fixture{
		Name:   "allow_cql",
		Config: fakePeeringConfig(),
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			return startFakePeering(t, "ACTIVE", "192.168.0.0/16")
		},
		Values: map[string][2]any{
			"peer_cidr_blocks": {[]any{"192.168.0.0/16", "10.1.0.0/16"}, []any{"10.2.0.0/16"}},
		},
	})
}

// TestVPCPeeringUpdateCIDRs adds a CIDR block to a peering. The API updates
// only an ACTIVE or INACTIVE peering. Then the update sends one PUT with all
// the blocks and keeps the peering. The plan replaces a peering in another
// status, as the last release did for each change.
func TestVPCPeeringUpdateCIDRs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		status      string
		wantReplace bool
	}{
		{status: "ACTIVE"},
		{status: "INACTIVE"},
		{status: "PENDING_ACCEPTANCE", wantReplace: true},
	} {
		t.Run(tt.status, func(t *testing.T) {
			t.Parallel()

			c, srv, state := startFakePeering(t, tt.status, "192.168.0.0/16")
			config := fakePeeringConfig()
			config["peer_cidr_blocks"] = []any{"192.168.0.0/16", "10.1.0.0/16"}

			if tt.wantReplace {
				diff, err := providertest.Plan(t, ResourceVPCPeering(), c, state, config)
				require.NoError(t, err)
				require.True(t, diff.RequiresNew(), "the plan does not replace the peering")
				return
			}

			start := len(srv.Calls())
			newState, diags := providertest.Apply(t, ResourceVPCPeering(), c, state, config)

			require.False(t, diags.HasError(), "%v", diags)
			puts := srv.CallsTo(http.MethodPut, fakePeerPath)
			require.Len(t, puts, 1)
			require.JSONEq(t, `{"cidrBlock":"192.168.0.0/16,10.1.0.0/16"}`, string(puts[0].Body))
			for _, call := range srv.Calls()[start:] {
				require.Contains(t, []string{http.MethodGet, http.MethodPut}, call.Method, "%s %s", call.Method, call.Path)
			}
			require.Equal(t, "pcx-1", newState.ID)
			require.Equal(t, "2", newState.Attributes["peer_cidr_blocks.#"])
			require.Equal(t, "10.1.0.0/16", newState.Attributes["peer_cidr_blocks.1"])
		})
	}
}

// TestVPCPeeringUpdateStatusChanged plans an update of an ACTIVE peering,
// which then leaves the ACTIVE status before the apply. The update fails
// before the PUT, tells what to do, and keeps the old CIDR blocks in the
// state, so that the next plan still shows the change.
func TestVPCPeeringUpdateStatusChanged(t *testing.T) {
	t.Parallel()

	c, srv, state := startFakePeering(t, "ACTIVE", "192.168.0.0/16")
	config := fakePeeringConfig()
	config["peer_cidr_blocks"] = []any{"192.168.0.0/16", "10.1.0.0/16"}
	diff, err := providertest.Plan(t, ResourceVPCPeering(), c, state, config)
	require.NoError(t, err)
	require.False(t, diff.RequiresNew())

	srv.Reply(http.MethodGet, fakePeerPath, model.VPCPeering{ID: 9, ExternalID: "pcx-1", Status: "EXPIRED"})
	newState, diags := ResourceVPCPeering().Apply(t.Context(), state, diff, c)

	require.True(t, diags.HasError())
	require.Equal(t, `Cannot update VPC peering "pcx-1" of cluster 42`, diags[0].Summary)
	require.Contains(t, diags[0].Detail, "Accept the peering in the peer account")
	require.Empty(t, srv.CallsTo(http.MethodPut, fakePeerPath))
	require.Equal(t, "1", newState.Attributes["peer_cidr_blocks.#"])
	require.Equal(t, "192.168.0.0/16", newState.Attributes["peer_cidr_blocks.0"])
}

// TestVPCPeeringUpdateProvisioning changes the CIDR blocks of an AWS peering
// that the peer account just accepted. The plan does not replace it. The API
// does not update it yet, so the apply asks the user to apply again and keeps
// the old CIDR blocks.
func TestVPCPeeringUpdateProvisioning(t *testing.T) {
	t.Parallel()

	c, srv, state := startFakePeering(t, "PROVISIONING", "192.168.0.0/16")
	config := fakePeeringConfig()
	config["peer_cidr_blocks"] = []any{"192.168.0.0/16", "10.1.0.0/16"}
	diff, err := providertest.Plan(t, ResourceVPCPeering(), c, state, config)
	require.NoError(t, err)
	require.False(t, diff.RequiresNew(), "the plan replaces the peering")

	newState, diags := ResourceVPCPeering().Apply(t.Context(), state, diff, c)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail, "Apply again in a few minutes")
	require.Empty(t, srv.CallsTo(http.MethodPut, fakePeerPath))
	require.Equal(t, "1", newState.Attributes["peer_cidr_blocks.#"])
}

// TestVPCPeeringUpdateRefused gets a refusal of the PUT with HTTP 200, as the
// API sends it. The state gets the CIDR blocks of the API, not the planned
// ones, so that the next plan still shows the change.
func TestVPCPeeringUpdateRefused(t *testing.T) {
	t.Parallel()

	c, srv, state := startFakePeering(t, "ACTIVE", "192.168.0.0/16")
	srv.Error(http.MethodPut, fakePeerPath, "the CIDR block overlaps")
	config := fakePeeringConfig()
	config["peer_cidr_blocks"] = []any{"192.168.0.0/16", "10.1.0.0/16"}

	newState, diags := providertest.Apply(t, ResourceVPCPeering(), c, state, config)

	require.True(t, diags.HasError())
	require.Contains(t, diags[0].Detail, "the CIDR block overlaps")
	require.Equal(t, "pcx-1", newState.ID)
	require.Equal(t, "1", newState.Attributes["peer_cidr_blocks.#"])
	require.Equal(t, "192.168.0.0/16", newState.Attributes["peer_cidr_blocks.0"])
}

// fakePeeringConfig is the configuration of the peering of startFakePeering
// with the CIDR block 192.168.0.0/16.
func fakePeeringConfig() map[string]any {
	return map[string]any{
		"cluster_id":       42,
		"datacenter":       "AWS_US_EAST_1",
		"peer_vpc_id":      "vpc-1",
		"peer_cidr_blocks": []any{"192.168.0.0/16"},
		"peer_region":      scyllatest.AWSRegion,
		"peer_account_id":  "123",
		"allow_cql":        true,
	}
}

// startFakePeering starts a fake API with peering pcx-1 (ID 9) of AWS cluster
// 42, in status, with cidrs, that allows CQL. A PUT on the peering sets its
// CIDR blocks. It returns the client, the server and the state that a read of
// the peering makes.
func startFakePeering(t *testing.T, status string, cidrs ...string) (*scylla.Client, *scyllatest.Server, *terraform.InstanceState) {
	t.Helper()

	srv := scyllatest.New(t)
	c := srv.MetaClient(t)

	var mu sync.Mutex
	peering := model.VPCPeering{
		ID: 9, ExternalID: "pcx-1", VPCID: "vpc-1", OwnerID: "123", Region: scyllatest.AWSRegion,
		CIDRList: cidrs, Status: status, AllowCQL: true,
	}
	current := func() model.VPCPeering {
		mu.Lock()
		defer mu.Unlock()
		return peering
	}

	srv.Reply(http.MethodGet, "/account/1/clusters", map[string]any{
		"clusters": []model.ClusterSummary{{ID: 42, DCCount: 1}},
	})
	cluster := scyllatest.Cluster(42)
	srv.Handle(http.MethodGet, fakeClusterPath, func(*http.Request, []byte) scyllatest.Response {
		cl := *cluster
		cl.VPCPeeringList = []model.VPCPeering{current()}
		return scyllatest.Response{Data: model.ClusterDetails{Cluster: cl}}
	})
	srv.Reply(http.MethodGet, fakeClusterPath+"/dc/420", cluster.Datacenter)
	srv.Handle(http.MethodGet, fakePeerPath, func(*http.Request, []byte) scyllatest.Response {
		return scyllatest.Response{Data: current()}
	})
	srv.Handle(http.MethodPut, fakePeerPath, func(_ *http.Request, body []byte) scyllatest.Response {
		var req struct {
			CIDRBlock string `json:"cidrBlock"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode the PUT body %s: %v", body, err)
		}
		mu.Lock()
		defer mu.Unlock()
		peering.CIDRList = strings.Split(req.CIDRBlock, ",")
		return scyllatest.Response{Data: peering}
	})

	state, diags := providertest.Read(t, ResourceVPCPeering(), c, providertest.State("pcx-1", map[string]string{"cluster_id": "42"}))
	if diags.HasError() || state == nil {
		t.Fatalf("read the fake peering: %v", diags)
	}

	return c, srv, state
}
