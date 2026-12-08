package allowlistrule

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const (
	allowlistRuleRetryTimeout    = 40 * time.Minute
	allowlistRuleDeleteTimeout   = 90 * time.Minute
	allowlistRuleRetryDelay      = 5 * time.Second
	allowlistRuleRetryMinTimeout = 3 * time.Second
)

func ResourceAllowlistRule() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceAllowlistRuleCreate,
		ReadContext:   resourceAllowlistRuleRead,
		DeleteContext: resourceAllowlistRuleDelete,

		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(allowlistRuleRetryTimeout),
			// Unused, as every change replaces the rule. It stays so that
			// configurations that set it stay valid.
			Update: schema.DefaultTimeout(allowlistRuleRetryTimeout),
			Delete: schema.DefaultTimeout(allowlistRuleDeleteTimeout),
		},

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Cluster ID. Changing it replaces the rule.",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeInt,
			},
			"cidr_block": {
				Description:      "Allowlisted CIDR block, for example `192.0.2.0/24`. For one IP address, use the prefix length `/32`.",
				Required:         true,
				ForceNew:         true,
				Type:             schema.TypeString,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IsCIDR),
			},
			"rule_id": {
				Description: "Rule ID",
				Computed:    true,
				Type:        schema.TypeInt,
			},
		},
	}
}

func resourceAllowlistRuleCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c         = meta.(*scylla.Client)
		clusterID = d.Get("cluster_id").(int)
		cidrBlock = d.Get("cidr_block").(string)
		rule      *model.AllowedIP
	)

	rules, err := c.CreateAllowlistRule(ctx, int64(clusterID), cidrBlock)
	if err != nil {
		return diag.Errorf("error creating allowlist rule: %s", err)
	}

	for i := range rules {
		r := &rules[i]

		if strings.EqualFold(r.Address, cidrBlock) {
			rule = r
			break
		}
	}

	if rule == nil {
		return diag.Errorf("unable to find allowlist rule for %q cidr block", cidrBlock)
	}

	d.SetId(strconv.Itoa(int(rule.ID)))
	return diag.FromErr(schemautils.Set(d, "rule_id", rule.ID))
}

func resourceAllowlistRuleRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c       = meta.(*scylla.Client)
		cluster *model.ClusterSummary
		rule    *model.AllowedIP
	)

	ruleID, err := strconv.ParseInt(d.Id(), 10, 64)
	if err != nil {
		return diag.Errorf("error reading id=%q: %s", d.Id(), err)
	}

	clusters, unreadable, err := c.ListClusters(ctx)
	if err != nil {
		return diag.Errorf("error reading cluster list: %s", err)
	}

	// The rules of a cluster are read by its ID, also while it has no
	// datacenter, so only the clusters the API could not read are unchecked.
lookup:
	for i := range clusters {
		cl := &clusters[i]

		rules, err := c.ListAllowlistRules(ctx, cl.ID)
		if err != nil {
			return diag.Errorf("error reading allowlist rules for cluster ID=%d: %s", cl.ID, err)
		}

		for j := range rules {
			r := &rules[j]

			if r.ID == ruleID {
				cluster = cl
				rule = r
				break lookup
			}
		}
	}

	if rule == nil && unreadable > 0 {
		return diag.Errorf("allowlist rule %d was not found, but %d of the clusters of the account could not be read, "+
			"and they may have it: try again later", ruleID, unreadable)
	}

	if rule == nil || cluster == nil {
		d.SetId("")
		return nil
	}

	s := schemautils.NewSetter(d)
	s.Set("cidr_block", rule.Address)
	s.Set("cluster_id", cluster.ID)
	s.Set("rule_id", rule.ID)
	return diag.FromErr(s.Err())
}

func resourceAllowlistRuleDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*scylla.Client)

	ruleID, err := strconv.ParseInt(d.Id(), 10, 64)
	if err != nil {
		return diag.Errorf("error reading id=%q: %s", d.Id(), err)
	}

	v, ok := d.GetOk("cluster_id")
	if !ok {
		return diag.Errorf("unable to read cluster ID from state file")
	}
	clusterID := int64(v.(int))

	err = c.DeleteAllowlistRule(ctx, clusterID, ruleID)
	switch {
	case err == nil, scylla.IsDeletedErr(err):
		return nil
	case scylla.IsForbiddenErr(err):
		return checkRuleGone(ctx, c, clusterID, ruleID, err)
	default:
		return diag.Errorf("error deleting allowlist rule: %s", err)
	}
}

// checkRuleGone returns no error when the cluster does not list the rule.
// The API sends 000002 for a rule that is not active, and also for a rule of
// another account. The list shows only the active rules. It can show the rule
// only when a new create of the same CIDR block made the rule active again.
func checkRuleGone(ctx context.Context, c *scylla.Client, clusterID, ruleID int64, deleteErr error) diag.Diagnostics {
	rules, err := c.ListAllowlistRules(ctx, clusterID)
	switch {
	case scylla.IsDeletedErr(err):
		return nil
	case err != nil:
		return diag.Errorf("error deleting allowlist rule: %s, and the check for the rule in cluster %d failed: %s",
			deleteErr, clusterID, err)
	case slices.ContainsFunc(rules, func(r model.AllowedIP) bool { return r.ID == ruleID }):
		return diag.Errorf("error deleting allowlist rule: %s", deleteErr)
	default:
		return nil
	}
}
