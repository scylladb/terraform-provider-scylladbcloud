package vpcpeering

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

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
