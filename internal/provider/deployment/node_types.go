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

func DataSourceNodeTypes() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the node types that a new cluster can use in a region. " +
			"ScyllaDB Cloud can refuse some combinations of node type and ScyllaDB version when it creates the cluster.",
		ReadContext: dataSourceNodeTypesRead,
		Schema: map[string]*schema.Schema{
			"cloud":  cloudArg(),
			"region": regionArg(),
			"node_types": {
				Description: "The node types of the region, in the order of the ScyllaDB Cloud console. " +
					"A node type can occur more than once, each time with a different disk size. " +
					"`name` is the value for the `node_type` argument of `scylladbcloud_cluster` (e.g. i8g.large). " +
					"`instance_family` is a value for `scaling.instance_families` (e.g. i8g). " +
					"`disk_size_gb` is the value for `node_disk_size`, the disk size in gigabytes. " +
					"`vcpus` is the number of virtual CPUs. " +
					"`memory_mib` is the memory in mebibytes.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"name":            {Type: schema.TypeString, Computed: true},
					"instance_family": {Type: schema.TypeString, Computed: true},
					"disk_size_gb":    {Type: schema.TypeInt, Computed: true},
					"vcpus":           {Type: schema.TypeInt, Computed: true},
					"memory_mib":      {Type: schema.TypeInt, Computed: true},
				}},
			},
		},
	}
}

func dataSourceNodeTypesRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	region := d.Get("region").(string)
	const failed = "Cannot read the node types of region %s"

	p, r, err := lookupCloudRegion(c.Meta, d)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	instances, err := c.ListNewClusterInstances(ctx, p.CloudProvider.ID, r.ID)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	nodeTypes := make([]map[string]any, 0, len(instances))
	for _, i := range instances {
		nodeTypes = append(nodeTypes, map[string]any{
			"name":            i.ExternalID,
			"instance_family": i.Family,
			"disk_size_gb":    i.TotalStorage,
			"vcpus":           i.CPUCount,
			"memory_mib":      i.Memory,
		})
	}

	d.SetId(fmt.Sprintf("%s/%s", p.CloudProvider.Name, r.ExternalID))
	s := schemautils.NewSetter(d)
	s.Set("node_types", nodeTypes)
	return diagerr.Internal(s.Err())
}
