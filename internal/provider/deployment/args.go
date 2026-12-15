package deployment

import (
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func cloudArg() *schema.Schema {
	return &schema.Schema{
		Description:      "The cloud provider, as in the `cloud` argument of `scylladbcloud_cluster`. Accepted values: AWS, GCP.",
		Type:             schema.TypeString,
		Required:         true,
		ValidateDiagFunc: validation.ToDiagFunc(validation.StringIsNotEmpty),
	}
}

func regionArg() *schema.Schema {
	return &schema.Schema{
		Description: "The region, as in the `region` argument of `scylladbcloud_cluster` (e.g. us-east-1). " +
			"The `scylladbcloud_regions` data source lists the regions.",
		Type:             schema.TypeString,
		Required:         true,
		ValidateDiagFunc: validation.ToDiagFunc(validation.StringIsNotEmpty),
	}
}

// lookupCloudRegion finds the cloud provider and the region that the
// arguments "cloud" and "region" of d name.
func lookupCloudRegion(meta *scylla.Cloudmeta, d *schema.ResourceData) (*scylla.CloudProvider, *model.CloudProviderRegion, error) {
	p, err := LookupCloud(meta, d.Get("cloud").(string))
	if err != nil {
		return nil, nil, err
	}
	r, err := LookupRegion(p, d.Get("region").(string))
	return p, r, err
}
