package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"testing"

	"github.com/hashicorp/go-cty/cty/msgpack"
	"github.com/hashicorp/terraform-plugin-go/tfprotov5"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// clusterV0State is the state of scyllatest.Cluster(3) as provider 1.5
// writes it.
func clusterV0State() map[string]any {
	return map[string]any{
		"id":                         "3",
		"cluster_id":                 3,
		"name":                       "cluster-3",
		"cloud":                      "AWS",
		"region":                     scyllatest.AWSRegion,
		"node_count":                 3,
		"byoa_id":                    nil,
		"user_api_interface":         "CQL",
		"alternator_write_isolation": "only_rmw_uses_lwt",
		"node_type":                  scyllatest.InstanceType,
		"node_dns_names":             []any{"node-0.3.example.com", "node-1.3.example.com", "node-2.3.example.com"},
		"node_private_ips":           []any{"10.0.0.1", "10.0.0.2", "10.0.0.3"},
		"cidr_block":                 "172.31.0.0/16",
		"scylla_version":             scyllatest.DefaultVersion,
		"enable_vpc_peering":         true,
		"enable_dns":                 true,
		"request_id":                 11,
		"datacenter":                 "AWS_US_EAST_1",
		"status":                     "ACTIVE",
		"timeouts":                   nil,
	}
}

// peeringV0State is the state of a peering as providers 1.4 and earlier
// write it, with the CIDR attributes in cidrs.
func peeringV0State(cidrs map[string]any) map[string]any {
	return with(map[string]any{
		"id":              "pcx-1",
		"cluster_id":      3,
		"datacenter":      "AWS_US_EAST_1",
		"peer_vpc_id":     "vpc-1",
		"peer_region":     scyllatest.AWSRegion,
		"peer_account_id": "123456789012",
		"allow_cql":       true,
		"vpc_peering_id":  9,
		"connection_id":   "pcx-1",
		"network_link":    "projects//global/networks/",
		"timeouts":        nil,
	}, cidrs)
}

// with returns a copy of m with the attributes of set.
func with(m, set map[string]any) map[string]any {
	out := maps.Clone(m)
	maps.Copy(out, set)
	return out
}

// TestStateUpgrade upgrades a state of each old schema version with this
// build, through all upgraders up to the current version, as Terraform does
// after a user upgrades the provider. The upgraded state must have the
// values in want.
func TestStateUpgrade(t *testing.T) {
	t.Parallel()

	diskSize := fmt.Sprint(scyllatest.InstanceDiskSize)
	tests := []struct {
		name     string
		resource string
		version  int64
		state    map[string]any
		// want are attributes of the upgraded state, in flatmap form. An
		// empty value is a null attribute.
		want map[string]string
	}{
		{
			// The upgrader reads the disk size of node_type from the API.
			name:     "cluster v0 from provider 1.5",
			resource: "scylladbcloud_cluster",
			version:  0,
			state:    clusterV0State(),
			want:     map[string]string{"node_disk_size": diskSize, "min_nodes": "3", "node_count": ""},
		},
		{
			name:     "cluster v1 from provider 1.9",
			resource: "scylladbcloud_cluster",
			version:  1,
			state:    with(clusterV0State(), map[string]any{"node_disk_size": scyllatest.InstanceDiskSize}),
			want:     map[string]string{"node_disk_size": diskSize, "min_nodes": "3", "node_count": ""},
		},
		{
			// No release writes version 2, only builds of the main
			// branch before release 1.10.
			name:     "cluster v2 from a build of main",
			resource: "scylladbcloud_cluster",
			version:  2,
			state: with(clusterV0State(), map[string]any{
				"node_disk_size": scyllatest.InstanceDiskSize,
				"min_nodes":      3,
			}),
			want: map[string]string{"node_disk_size": diskSize, "min_nodes": "3", "node_count": "3"},
		},
		{
			// Providers 1.3 and earlier have only peer_cidr_block.
			name:     "peering v0 from provider 1.3",
			resource: "scylladbcloud_vpc_peering",
			version:  0,
			state:    peeringV0State(map[string]any{"peer_cidr_block": "10.1.0.0/16"}),
			want:     map[string]string{"peer_cidr_blocks.#": "1", "peer_cidr_blocks.0": "10.1.0.0/16"},
		},
		{
			// The create of 1.3 does not read, so until the next refresh
			// the state has peer_cidr_block as configured.
			name:     "peering v0 with a list of blocks from a create of provider 1.3",
			resource: "scylladbcloud_vpc_peering",
			version:  0,
			state:    peeringV0State(map[string]any{"peer_cidr_block": "10.1.0.0/16, 10.2.0.0/16,"}),
			want: map[string]string{
				"peer_cidr_blocks.#": "2",
				"peer_cidr_blocks.0": "10.1.0.0/16",
				"peer_cidr_blocks.1": "10.2.0.0/16",
			},
		},
		{
			// The read of 1.4 sets peer_cidr_block to the first block.
			name:     "peering v0 with two blocks from provider 1.4",
			resource: "scylladbcloud_vpc_peering",
			version:  0,
			state: peeringV0State(map[string]any{
				"peer_cidr_block":  "10.1.0.0/16",
				"peer_cidr_blocks": []any{"10.1.0.0/16", "10.2.0.0/16"},
			}),
			want: map[string]string{
				"peer_cidr_blocks.#": "2",
				"peer_cidr_blocks.0": "10.1.0.0/16",
				"peer_cidr_blocks.1": "10.2.0.0/16",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := New(context.Background())
			p.SetMeta(scyllatest.New(t).MetaClient(t))

			state := upgradeState(t, p, tt.resource, tt.version, tt.state)
			for k, want := range tt.want {
				require.Equal(t, want, state.Attributes[k], "attribute %s of the upgraded state", k)
			}
		})
	}
}

// upgradeState upgrades state, which has schema version, as Terraform asks
// the provider to.
func upgradeState(t *testing.T, p *schema.Provider, resource string, version int64, state map[string]any) *terraform.InstanceState {
	t.Helper()
	raw, err := json.Marshal(state)
	require.NoError(t, err)
	resp, err := schema.NewGRPCProviderServer(p).UpgradeResourceState(context.Background(), &tfprotov5.UpgradeResourceStateRequest{
		TypeName: resource,
		Version:  version,
		RawState: &tfprotov5.RawState{JSON: raw},
	})
	require.NoError(t, err)
	require.Empty(t, resp.Diagnostics, "upgrade")

	r := p.ResourcesMap[resource]
	v, err := msgpack.Unmarshal(resp.UpgradedState.MsgPack, r.CoreConfigSchema().ImpliedType())
	require.NoError(t, err)
	return terraform.NewInstanceStateShimmedFromValue(v, r.SchemaVersion)
}
