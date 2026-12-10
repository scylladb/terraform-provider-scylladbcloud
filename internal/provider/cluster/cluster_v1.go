package cluster

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// resourceClusterV1 returns the schema of version 1, which providers 1.6 to
// 1.9 write. It is version 0 with node_disk_size.
func resourceClusterV1() *schema.Resource {
	r := resourceClusterV0()
	r.Schema["node_disk_size"] = &schema.Schema{
		ForceNew: true,
		Optional: true,
		Computed: true,
		Type:     schema.TypeInt,
	}
	return r
}

func resourceClusterUpgradeV1(_ context.Context, rawState map[string]any, _ any) (map[string]any, error) {
	nodeCount, ok := rawState["node_count"]
	if !ok {
		return nil, fmt.Errorf(`"node_count" is undefined`)
	}

	// Migrate node_count to min_nodes.
	// node_count is now a computed attribute (current node count),
	// so we delete it from state to let it be recomputed on the next read.
	rawState["min_nodes"] = nodeCount
	delete(rawState, "node_count")

	return rawState, nil
}
