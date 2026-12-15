package deployment

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func DataSourceAvailabilityZones() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the availability zones of a region in a cloud account. " +
			"A node type can be unavailable in some of these zones. Then the create of a cluster with that node type in such a zone fails.",
		ReadContext: dataSourceAvailabilityZonesRead,
		Schema: map[string]*schema.Schema{
			"cloud":  cloudArg(),
			"region": regionArg(),
			"byoa_id": {
				Description: "The ID of your cloud account (BYOA) in ScyllaDB Cloud, as in the `byoa_id` argument of `scylladbcloud_cluster`. " +
					"If not set, the data source lists the zones of the cloud account of ScyllaDB Cloud.",
				Type:             schema.TypeInt,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
			},
			"zone_ids": {
				Description: "The availability zone IDs, the values for the `availability_zone_ids` argument of `scylladbcloud_cluster` " +
					"(e.g. use1-az1 on AWS, us-central1-a on GCP), in sorted order.",
				Type:     schema.TypeList,
				Computed: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
			},
		},
	}
}

func dataSourceAvailabilityZonesRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	region := d.Get("region").(string)
	const failed = "Cannot read the availability zones of region %s"

	p, r, err := lookupCloudRegion(c.Meta, d)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	byoaID := int64(d.Get("byoa_id").(int))
	accountID, err := CloudAccountID(ctx, c, p, byoaID)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	zones, err := c.ListAvailabilityZoneIDs(ctx, accountID, r.ID)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	id := fmt.Sprintf("%s/%s", p.CloudProvider.Name, r.ExternalID)
	if byoaID != 0 {
		id = fmt.Sprintf("%s/%d", id, byoaID)
	}
	d.SetId(id)
	s := schemautils.NewSetter(d)
	s.Set("zone_ids", zones)
	return diagerr.Internal(s.Err())
}
