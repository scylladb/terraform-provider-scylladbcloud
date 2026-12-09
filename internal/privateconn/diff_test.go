package privateconn_test

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
)

func statusResource() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"name":   {Type: schema.TypeString, Optional: true},
			"status": {Type: schema.TypeString, Computed: true},
		},
		CustomizeDiff: privateconn.StatusDiff,
	}
}

func TestStatusDiff(t *testing.T) {
	tests := []struct {
		status       string
		wantComputed bool
		wantNew      bool
	}{
		{status: "FAILED", wantComputed: true},
		{status: "PENDING", wantComputed: true},
		{status: "DELETING", wantComputed: true, wantNew: true},
		{status: "ACTIVE"},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			state := &terraform.InstanceState{
				ID:         "12",
				Attributes: map[string]string{"id": "12", "name": "n", "status": tt.status},
			}
			config := terraform.NewResourceConfigRaw(map[string]any{"name": "n"})

			diff, err := statusResource().Diff(context.Background(), state, config, nil)
			require.NoError(t, err)

			if !tt.wantComputed {
				require.Nil(t, diff)
				return
			}
			require.NotNil(t, diff)
			require.True(t, diff.Attributes["status"].NewComputed)
			require.Equal(t, tt.wantNew, diff.RequiresNew())
			require.Equal(t, tt.wantNew, diff.Attributes["status"].RequiresNew)
		})
	}
}

func TestSuppressCase(t *testing.T) {
	require.True(t, privateconn.SuppressCase("datacenter", "aws_us_east_1", "AWS_US_EAST_1", nil))
	require.False(t, privateconn.SuppressCase("datacenter", "AWS_US_EAST_1", "AWS_US_EAST_2", nil))
}
