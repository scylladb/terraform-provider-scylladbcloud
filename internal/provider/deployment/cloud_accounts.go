package deployment

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func DataSourceCloudAccounts() *schema.Resource {
	return &schema.Resource{
		Description: "Lists your cloud accounts (BYOA) that are connected to ScyllaDB Cloud. " +
			"Use it to find the value for the `byoa_id` argument of `scylladbcloud_cluster`. " +
			"The list does not have the cloud accounts of ScyllaDB Cloud, because a cluster without `byoa_id` uses them.",
		ReadContext: dataSourceCloudAccountsRead,
		Schema: map[string]*schema.Schema{
			"cloud_accounts": {
				Description: "Your cloud accounts, sorted by `byoa_id`. The list is empty if you have none. " +
					"`byoa_id` is the value for the `byoa_id` argument of `scylladbcloud_cluster`. " +
					"`cloud` is the cloud provider, AWS or GCP. " +
					"`external_id` is the AWS account ID, or the GCP project for GCP. It is empty if the setup of the account is not complete. " +
					"`status` is `NEW` until the setup of the account is complete, and then `ACTIVE`. Only an `ACTIVE` account can get a cluster.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"byoa_id":     {Type: schema.TypeInt, Computed: true},
					"cloud":       {Type: schema.TypeString, Computed: true},
					"external_id": {Type: schema.TypeString, Computed: true},
					"status":      {Type: schema.TypeString, Computed: true},
				}},
			},
		},
	}
}

func dataSourceCloudAccountsRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	const failed = "Cannot read the cloud accounts"

	accounts, err := c.ListCloudAccounts(ctx)
	if err != nil {
		return diagerr.Errorf(err, failed)
	}

	slices.SortFunc(accounts, func(a, b model.CloudAccount) int { return cmp.Compare(a.ID, b.ID) })

	out := make([]map[string]any, 0, len(accounts))
	for _, a := range accounts {
		if !a.IsBYOA() {
			continue
		}
		p := c.Meta.ProviderByID(a.CloudProviderID)
		if p == nil {
			return diagerr.WithAction(
				fmt.Errorf("the provider does not know cloud provider ID %d of cloud account %d", a.CloudProviderID, a.ID),
				diagerr.Support, failed)
		}
		out = append(out, map[string]any{
			"byoa_id":     a.ID,
			"cloud":       p.CloudProvider.Name,
			"external_id": a.Properties.ExternalID,
			"status":      a.State,
		})
	}

	d.SetId(strconv.FormatInt(c.AccountID, 10))
	s := schemautils.NewSetter(d)
	s.Set("cloud_accounts", out)
	return diagerr.Internal(s.Err())
}
