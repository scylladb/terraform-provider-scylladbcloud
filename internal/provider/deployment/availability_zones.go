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
			"A node type can be unavailable in some zones of a region, and the create of a cluster with that node type in such a zone fails. " +
			"Set `node_type` to list only the zones where the node type is available.",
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
			"node_type": {
				Description: "The node type, as in the `node_type` argument of `scylladbcloud_cluster` (e.g. i8g.large). " +
					"The `scylladbcloud_node_types` data source lists the node types. An unknown node type gives an error. " +
					"If set, the data source lists only the zones where this node type is available. " +
					"`zone_ids` is empty when the node type is not available in any zone.",
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringIsNotEmpty),
			},
			"zone_ids": {
				Description: "The availability zone IDs, the values for the `availability_zone_ids` argument of `scylladbcloud_cluster` " +
					"(e.g. use1-az1 on AWS, us-central1-a on GCP), in sorted order. " +
					"The list can change when the cloud provider changes its offer, and a change of `availability_zone_ids` replaces the cluster. " +
					"To prevent this, copy the IDs into the configuration or use `ignore_changes`.",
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

	id := fmt.Sprintf("%s/%s", p.CloudProvider.Name, r.ExternalID)

	byoaID := int64(d.Get("byoa_id").(int))
	accountID, err := CloudAccountID(ctx, c, p, byoaID)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}
	if byoaID != 0 {
		id = fmt.Sprintf("%s/%d", id, byoaID)
	}

	var instanceTypeID int64
	if nodeType := d.Get("node_type").(string); nodeType != "" {
		instances, err := c.ListCloudProviderInstancesPerRegion(ctx, p.CloudProvider.ID, r.ID)
		if err != nil {
			return diagerr.Errorf(fmt.Errorf("cannot read the node types: %w", err), failed, region)
		}
		// On GCP, a name can have one instance per disk size. All of them
		// are the same machine type, so each one gives the same zones.
		instance, err := LookupNodeType(p, instances, r.ExternalID, nodeType)
		if err != nil {
			return diagerr.Errorf(err, failed, region)
		}
		instanceTypeID = instance.ID
		id = fmt.Sprintf("%s/%s", id, instance.ExternalID)
	}

	zones, err := c.ListAvailabilityZoneIDs(ctx, accountID, r.ID, instanceTypeID)
	if err != nil {
		return diagerr.Errorf(err, failed, region)
	}

	d.SetId(id)
	s := schemautils.NewSetter(d)
	s.Set("zone_ids", zones)
	return diagerr.Internal(s.Err())
}
