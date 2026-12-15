package deployment

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func DataSourceVectorSearchNodeTypes() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the node types that vector search nodes can use in a region. " +
			"Vector search nodes have their own node types, which are different from the node types of the cluster nodes.",
		ReadContext: dataSourceVectorSearchNodeTypesRead,
		Schema: map[string]*schema.Schema{
			"cloud":  cloudArg(),
			"region": regionArg(),
			"node_types": {
				Description: "The vector search node types of the region, in the order of the ScyllaDB Cloud console. " +
					"`name` is the value for the `node_type` argument of `scylladbcloud_vector_search` (e.g. r7g.large). " +
					"`instance_family` is the instance family (e.g. r7g). " +
					"`vcpus` is the number of virtual CPUs. " +
					"`memory_mib` is the memory in mebibytes. " +
					"`free_tier` is true for a node type that a free trial cluster accepts.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"name":            {Type: schema.TypeString, Computed: true},
					"instance_family": {Type: schema.TypeString, Computed: true},
					"vcpus":           {Type: schema.TypeInt, Computed: true},
					"memory_mib":      {Type: schema.TypeInt, Computed: true},
					"free_tier":       {Type: schema.TypeBool, Computed: true},
				}},
			},
		},
	}
}

func dataSourceVectorSearchNodeTypesRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	region := d.Get("region").(string)
	const failed = "Cannot read the vector search node types of region %s"

	p, r, err := lookupCloudRegion(c.Meta, d)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	instances, err := c.ListVectorSearchInstances(ctx, p.CloudProvider.ID, r.ID)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	nodeTypes := make([]map[string]any, 0, len(instances))
	for _, i := range instances {
		nodeTypes = append(nodeTypes, map[string]any{
			"name":            i.ExternalID,
			"instance_family": i.Family,
			"vcpus":           i.CPUCount,
			"memory_mib":      i.Memory,
			"free_tier":       i.FreeTier,
		})
	}

	d.SetId(fmt.Sprintf("%s/%s", p.CloudProvider.Name, r.ExternalID))
	s := schemautils.NewSetter(d)
	s.Set("node_types", nodeTypes)
	return diagerr.Internal(s.Err())
}
