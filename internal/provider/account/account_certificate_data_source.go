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

// noAccountCA is the action for UNKNOWN_ERROR. The API sends this error
// when the account has no CA certificate, but also for other errors.
const noAccountCA = "Possibly the account has no CA certificate. " +
	"To verify TLS connections to a cluster, use the `ca_certificate` attribute of `scylladbcloud_cluster`. " +
	"If the account must have a CA certificate, contact ScyllaDB Cloud support."

func DataSourceAccountCertificate() *schema.Resource {
	return &schema.Resource{
		Description: "Reads the CA certificate of the ScyllaDB Cloud account of the API token that the provider uses. " +
			"An account has a CA certificate only if ScyllaDB Cloud made one for it. " +
			"This CA signs the CA certificates of the new clusters of the account. " +
			"A client that trusts the account CA certificate can verify TLS connections to these clusters. " +
			"The read fails when the account has no CA certificate. " +
			"For one cluster, use the `ca_certificate` attribute of `scylladbcloud_cluster`.",

		ReadContext: dataSourceAccountCertificateRead,

		Schema: map[string]*schema.Schema{
			"ca_certificate": {
				Description: "The PEM-encoded CA certificate of the account. It is public: it does not include the private key.",
				Type:        schema.TypeString,
				Computed:    true,
			},
		},
	}
}

func dataSourceAccountCertificateRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	const failed = "Cannot read the CA certificate of account %d"
	cert, err := c.GetAccountCertificate(ctx)
	switch {
	case scylla.IsUnknownErr(err):
		return diagerr.WithAction(err, noAccountCA, failed, c.AccountID)
	case err != nil:
		return diagerr.Errorf(err, failed, c.AccountID)
	}

	d.SetId(strconv.FormatInt(c.AccountID, 10))
	s := schemautils.NewSetter(d)
	s.Set("ca_certificate", cert.Content)
	return diagerr.Internal(s.Err())
}
