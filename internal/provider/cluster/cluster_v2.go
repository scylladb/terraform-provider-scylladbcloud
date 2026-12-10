package cluster

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// resourceClusterV2 returns the schema of version 2. It is version 1 with
// min_nodes, and node_count is computed. No release writes version 2:
// release 1.10 went from version 1 to version 3. Only builds of the main
// branch between the two changes write it.
func resourceClusterV2() *schema.Resource {
	r := resourceClusterV1()
	r.Schema["node_count"] = &schema.Schema{
		Computed: true,
		Type:     schema.TypeInt,
	}
	r.Schema["min_nodes"] = &schema.Schema{
		Required: true,
		Type:     schema.TypeInt,
	}
	return r
}

// resourceClusterUpgradeV2 migrates state from version 2 to version 3.
// This migration adds the availability_zone_ids field which will be
// populated on the next read from the server.
func resourceClusterUpgradeV2(_ context.Context, rawState map[string]any, _ any) (map[string]any, error) {
	// availability_zone_ids is a new computed+optional field.
	// No migration needed - the field will be populated on the next read.
	return rawState, nil
}
