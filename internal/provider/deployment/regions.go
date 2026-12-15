package deployment

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func DataSourceRegions() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the regions where ScyllaDB Cloud can deploy a cluster on a cloud provider.",
		ReadContext: dataSourceRegionsRead,
		Schema: map[string]*schema.Schema{
			"cloud": cloudArg(),
			"regions": {
				Description: "The regions of the cloud provider, in the order of the ScyllaDB Cloud console. " +
					"`name` is the value for the `region` argument of `scylladbcloud_cluster` (e.g. us-east-1). " +
					"`full_name` is the descriptive name of the region. " +
					"`continent` is the area that the ScyllaDB Cloud console shows the region in (e.g. Europe).",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"name":      {Type: schema.TypeString, Computed: true},
					"full_name": {Type: schema.TypeString, Computed: true},
					"continent": {Type: schema.TypeString, Computed: true},
				}},
			},
		},
	}
}

func dataSourceRegionsRead(_ context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	cloud := d.Get("cloud").(string)

	p, err := LookupCloud(c.Meta, cloud)
	if err != nil {
		return diagerr.Errorf(err, "Cannot read the regions of cloud %s", cloud)
	}

	regions := make([]map[string]any, 0, len(p.CloudProviderRegions.Regions))
	for _, r := range p.CloudProviderRegions.Regions {
		regions = append(regions, map[string]any{
			"name":      r.ExternalID,
			"full_name": r.FullName,
			"continent": r.Continent,
		})
	}

	d.SetId(p.CloudProvider.Name)
	s := schemautils.NewSetter(d)
	s.Set("regions", regions)
	return diagerr.Internal(s.Err())
}
