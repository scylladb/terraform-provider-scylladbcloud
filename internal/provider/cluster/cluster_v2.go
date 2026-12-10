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

// resourceClusterUpgradeV2 returns the state unchanged. The change from
// version 2 to version 3 added only availability_zone_ids, which is optional
// and computed, so the next read sets it. The SDK requires one upgrader for
// each version below SchemaVersion, so this upgrader must stay.
func resourceClusterUpgradeV2(_ context.Context, rawState map[string]any, _ any) (map[string]any, error) {
	return rawState, nil
}
