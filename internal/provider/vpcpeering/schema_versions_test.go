package vpcpeering

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHistoricalSchemaInternalValidate(t *testing.T) {
	t.Parallel()
	if err := resourceVPCPeeringV0().InternalValidate(nil, true); err != nil {
		t.Fatalf("vpc peering schema v0 is invalid: %s", err)
	}
}

// TestResourceVPCPeeringUpgradeV0 checks that a state from provider 1.4 or
// earlier, with peer_cidr_block, keeps its CIDR blocks in peer_cidr_blocks.
func TestResourceVPCPeeringUpgradeV0(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		state map[string]any
		want  map[string]any
	}{
		"one block": {
			state: map[string]any{"peer_vpc_id": "vpc-1", "peer_cidr_block": "172.31.0.0/16"},
			want:  map[string]any{"peer_vpc_id": "vpc-1", "peer_cidr_blocks": []any{"172.31.0.0/16"}},
		},
		"blocks with spaces and an empty item": {
			state: map[string]any{"peer_cidr_block": "172.31.0.0/16, 172.32.0.0/16,"},
			want:  map[string]any{"peer_cidr_blocks": []any{"172.31.0.0/16", "172.32.0.0/16"}},
		},
		"empty peer_cidr_block": {
			state: map[string]any{"peer_cidr_block": ""},
			want:  map[string]any{"peer_cidr_blocks": []any(nil)},
		},
		"no peer_cidr_block": {
			state: map[string]any{"peer_vpc_id": "vpc-1"},
			want:  map[string]any{"peer_vpc_id": "vpc-1"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := resourceVPCPeeringUpgradeV0(t.Context(), tt.state, nil)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
