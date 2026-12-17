package cluster

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// listedClusterStatuses are the statuses that the cluster list can have.
var listedClusterStatuses = []string{"QUEUED", "BOOTSTRAPPING", "ACTIVE", "BOOTSTRAP_ERROR"}

func DataSourceClusters() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the clusters of the account. Clusters that are deleted or being deleted are not in the list. " +
			"To read the datacenters and the nodes of a cluster, use the `scylladbcloud_cluster` data source.",

		ReadContext: dataSourceClustersRead,

		Schema: map[string]*schema.Schema{
			"name_regex": {
				Description: "A regular expression (RE2 syntax). Only the clusters whose name matches it are in the list. " +
					"To match the full name, use `^` and `$`.",
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringIsValidRegExp),
			},
			"status": {
				Description: "Only the clusters with this status are in the list. " +
					"Accepted values: `QUEUED`, `BOOTSTRAPPING`, `ACTIVE`, `BOOTSTRAP_ERROR`.",
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice(listedClusterStatuses, false)),
			},
			"clusters": {
				Description: "The clusters that match the filters, sorted by ID. " +
					"`cluster_id` is the ID of the cluster, `name` its name and `status` its status.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"cluster_id": {Type: schema.TypeInt, Computed: true},
					"name":       {Type: schema.TypeString, Computed: true},
					"status":     {Type: schema.TypeString, Computed: true},
				}},
			},
		},
	}
}

func dataSourceClustersRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	nameRegex, err := regexp.Compile(d.Get("name_regex").(string))
	if err != nil {
		return diagerr.WithAction(err, "Correct name_regex.", "Cannot list the clusters")
	}
	status := d.Get("status").(string)

	clusters, unreadable, err := c.ListClusters(ctx)
	if err != nil {
		return diagerr.Errorf(err, "Cannot list the clusters")
	}

	clusters = slices.DeleteFunc(clusters, func(cl model.ClusterSummary) bool {
		return !nameRegex.MatchString(cl.ClusterName) || (status != "" && cl.Status != status)
	})
	slices.SortFunc(clusters, func(a, b model.ClusterSummary) int { return cmp.Compare(a.ID, b.ID) })

	out := make([]map[string]any, 0, len(clusters))
	for _, cl := range clusters {
		out = append(out, map[string]any{
			"cluster_id": cl.ID,
			"name":       cl.ClusterName,
			"status":     cl.Status,
		})
	}

	d.SetId(strconv.FormatInt(c.AccountID, 10))
	if err := schemautils.Set(d, "clusters", out); err != nil {
		return diagerr.Internal(err)
	}

	if unreadable == 0 {
		return nil
	}
	return diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("The API could not read %d of the clusters of the account", unreadable),
		Detail: "The list does not include these clusters, also if they match the filters. " +
			"Try again. If the warning continues, contact ScyllaDB Cloud support.",
	}}
}
