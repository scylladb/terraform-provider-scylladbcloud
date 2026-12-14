// Package stack implements scylladbcloud_stack. byok-stack-service
// (siren-byok) writes it into the GCP BYOA and BYOK Terraform templates
// that customers download and apply. It creates no cloud resource. When
// Terraform applies the template, the resource sends the IDs that GCP
// assigned to the template's resources to /webhook/stack, so that ScyllaDB
// Cloud can use them.
//
// The resource works only with the stack token and attributes that the
// generated templates contain, so it has no docs page.
package stack

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

const (
	stackTimeout = 60 * time.Second
)

func ResourceStack() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceStackCreate,
		ReadContext:   resourceStackRead,
		UpdateContext: resourceStackUpdate,
		DeleteContext: resourceStackDelete,

		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(stackTimeout),
			Update: schema.DefaultTimeout(stackTimeout),
			Delete: schema.DefaultTimeout(stackTimeout),
		},

		Description: "Internal resource used by the ScyllaDB Cloud Stacks API integration. " +
			"It is not supported for direct use and may change without notice.",

		Schema: map[string]*schema.Schema{
			"attributes": {
				Description: "List of managed resources",
				Required:    true,
				Type:        schema.TypeMap,
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
			},
		},
	}
}

func resourceStackCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c = meta.(*scylla.Client)
		s = &model.Stack{
			RequestType:        "Create",
			ResourceProperties: d.Get("attributes").(map[string]interface{}),
		}
	)

	id, err := sendStack(ctx, c, s)
	if err != nil {
		return diagerr.Errorf(err, "Cannot create the stack")
	}

	d.SetId(id)

	return nil
}

// resourceStackRead does nothing: the provider only sends Create, Update and
// Delete events to the Stacks API and never reads a stack back, so the
// configured attributes are the whole state.
func resourceStackRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	return nil
}

func resourceStackUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c = meta.(*scylla.Client)
		s = &model.Stack{
			RequestType:        "Update",
			ResourceProperties: d.Get("attributes").(map[string]interface{}),
		}
	)

	_, err := sendStack(ctx, c, s)
	if err != nil {
		return diagerr.Errorf(err, "Cannot update stack %s", d.Id())
	}

	return nil
}

func resourceStackDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c = meta.(*scylla.Client)
		s = &model.Stack{
			RequestType:        "Delete",
			ResourceProperties: d.Get("attributes").(map[string]interface{}),
		}
	)

	_, err := sendStack(ctx, c, s)
	if err != nil {
		return diagerr.Errorf(err, "Cannot delete stack %s", d.Id())
	}

	return nil
}

// sendStack posts a stack event to the endpoint, which the templates set to
// /webhook/stack. The token is "<stack ID>:<stack secret>", and the request
// carries an HMAC of the body keyed with the secret instead of a bearer
// token. The stack ID becomes the resource ID.
func sendStack(ctx context.Context, c *scylla.Client, s *model.Stack) (string, error) {
	auth := strings.Split(c.Token, ":")

	if len(auth) != 2 {
		return "", diagerr.Config(errors.New(`the provider token is not in the format "<stack ID>:<stack secret>"`))
	}

	req := c.V2.Request(ctx, "POST", s, "/")

	if err := c.V2.BasicSign(req, auth[0], []byte(auth[1])); err != nil {
		return "", fmt.Errorf("cannot sign the request: %w", err)
	}

	if _, err := c.V2.Do(req, s); err != nil {
		return "", err
	}

	return auth[0], nil
}
