// Package account holds the data sources for the account of the API token.
package account

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func DataSourceAccount() *schema.Resource {
	return &schema.Resource{
		Description: "Reads the ScyllaDB Cloud account of the API token that the provider uses.",

		ReadContext: dataSourceAccountRead,

		Schema: map[string]*schema.Schema{
			"account_id": {
				Description: "The ID of the account.",
				Type:        schema.TypeInt,
				Computed:    true,
			},
			"name": {
				Description: "The name of the account.",
				Type:        schema.TypeString,
				Computed:    true,
			},
			"status": {
				Description: "The status of the account: `ACTIVE`, `INACTIVE` or `DELETED`.",
				Type:        schema.TypeString,
				Computed:    true,
			},
			"role": {
				Description: "The role of the API token in the account: `ADMIN`, `MAINTAINER` or `VIEWER`.",
				Type:        schema.TypeString,
				Computed:    true,
			},
		},
	}
}

func dataSourceAccountRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	a, err := meta.(*scylla.Client).GetDefaultAccount(ctx)
	if err != nil {
		return diagerr.Errorf(err, "Cannot read the account")
	}

	d.SetId(strconv.FormatInt(a.AccountID, 10))
	s := schemautils.NewSetter(d)
	s.Set("account_id", a.AccountID)
	s.Set("name", a.Name)
	s.Set("status", a.AccountStatus)
	s.Set("role", a.Role)
	return diagerr.Internal(s.Err())
}
