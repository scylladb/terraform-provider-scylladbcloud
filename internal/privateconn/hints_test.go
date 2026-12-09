package privateconn_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
)

func TestHint(t *testing.T) {
	const fallback = "contact ScyllaDB Cloud support with this error code"

	tests := []struct {
		code string
		want string
	}{
		{"080022", "contact ScyllaDB Cloud support to use private connections"},
		{"000000", "a cluster created without private networking"},
		{"000001", "too many requests; try again later"},
		{"000002", "the token lacks permission for this action"},
		{"080004", "the datacenter is not ready for connections yet"},
		{"080005", "the cluster is not ACTIVE"},
		{"080015", "check each allowed_principals entry"},
		{"080019", "1 to 200 characters"},
		{"080020", "a datacenter on another cloud than this resource supports"},
		{"080023", "without private connection support"},
		{"080032", "TLS-only private connections"},
		{"080033", "client-to-node encryption"},
		{"080034", "CQL clusters only"},
		{"080030", fallback},
		{"080035", fallback},
		{"999999", fallback},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			require.Contains(t, privateconn.Hint(tt.code), tt.want)
		})
	}

	require.Empty(t, privateconn.Hint(""))
}
