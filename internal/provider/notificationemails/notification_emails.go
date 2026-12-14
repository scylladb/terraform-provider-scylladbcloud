// Package notificationemails implements scylladbcloud_notification_emails,
// the list of addresses that get the notifications of all clusters of the
// account. The API has calls only to read the list and to replace it with a
// list that is not empty.
package notificationemails

import (
	"context"
	"fmt"
	"net/mail"
	"strconv"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func ResourceNotificationEmails() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceNotificationEmailsCreate,
		ReadContext:   resourceNotificationEmailsRead,
		UpdateContext: resourceNotificationEmailsUpdate,
		DeleteContext: resourceNotificationEmailsDelete,

		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Description: "Manages the email addresses that get the notifications of all clusters of the account. " +
			"The account has one list, so use one resource for each account. " +
			"A cluster that has its own addresses in the ScyllaDB Cloud console uses them in place of this list. " +
			"Create replaces the addresses that the account has. " +
			"ScyllaDB Cloud cannot remove all addresses, so destroy keeps the addresses " +
			"and only removes the resource from the Terraform state.",

		Schema: map[string]*schema.Schema{
			"emails": {
				Description: "The email addresses, with or without a name, " +
					"for example `ops@example.com` or `Ops <ops@example.com>`. " +
					"Set at least one address. The order of the addresses is not important.",
				Required: true,
				Type:     schema.TypeSet,
				MinItems: 1,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validateEmail,
				},
			},
		},
	}
}

// validateEmail does the same check as ScyllaDB Cloud, which accepts each
// address that net/mail can parse.
func validateEmail(v any, _ cty.Path) diag.Diagnostics {
	s := v.(string)
	if _, err := mail.ParseAddress(s); err != nil {
		return diag.Errorf("emails: %q is not a valid email address (%s). "+
			"Use an address such as \"ops@example.com\" or \"Ops <ops@example.com>\"", s, err)
	}
	return nil
}

func resourceNotificationEmailsCreate(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	if diags := setEmails(ctx, c, d); diags != nil {
		return diags
	}

	d.SetId(accountID(c))
	return nil
}

func resourceNotificationEmailsRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	if diags := checkAccount(c, d); diags != nil {
		return diags
	}

	emails, err := c.GetNotificationEmails(ctx)
	if err != nil {
		return diagerr.Errorf(err, "Cannot read the notification emails of account %s", d.Id())
	}

	return diagerr.Internal(schemautils.Set(d, "emails", emails))
}

func resourceNotificationEmailsUpdate(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	// A plan with -refresh=false does not read the resource before the update.
	if diags := checkAccount(c, d); diags != nil {
		return diags
	}

	return setEmails(ctx, c, d)
}

func resourceNotificationEmailsDelete(_ context.Context, d *schema.ResourceData, _ any) diag.Diagnostics {
	return diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("The notification emails of account %s did not change", d.Id()),
		Detail: "ScyllaDB Cloud cannot remove all notification email addresses of an account. " +
			"Terraform removed the resource from its state, and the account keeps its addresses.\n\n" +
			"To change the addresses, use the ScyllaDB Cloud console.",
	}}
}

// setEmails replaces the addresses of the account with the configured ones.
func setEmails(ctx context.Context, c *scylla.Client, d *schema.ResourceData) diag.Diagnostics {
	emails, err := schemautils.ConvertListToConcrete[string](d.Get("emails").(*schema.Set).List())
	if err != nil {
		return diagerr.Internal(err)
	}

	if err := c.SetNotificationEmails(ctx, emails); err != nil {
		return diagerr.Errorf(err, "Cannot set the notification emails of account %d", c.AccountID)
	}
	return nil
}

// checkAccount refuses a state of another account. An import can set any
// ID, and a new provider token can be of another account.
func checkAccount(c *scylla.Client, d *schema.ResourceData) diag.Diagnostics {
	if id := accountID(c); d.Id() != id {
		return diagerr.WithAction(nil,
			fmt.Sprintf("Import the notification emails with the account ID %s. "+
				"If the state is of another account, use a provider token of that account.", id),
			"The notification emails ID %q is not the account ID %s of the provider token", d.Id(), id)
	}
	return nil
}

func accountID(c *scylla.Client) string {
	return strconv.FormatInt(c.AccountID, 10)
}
