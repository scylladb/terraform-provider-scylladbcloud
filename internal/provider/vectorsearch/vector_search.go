// Package vectorsearch has the resource that manages the vector search nodes
// of a cluster datacenter.
package vectorsearch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/datacenter"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

const vectorSearchTimeout = 60 * time.Minute

func ResourceVectorSearch() *schema.Resource {
	return &schema.Resource{
		Description: "Manages the vector search nodes of one datacenter of a cluster. " +
			"A datacenter can have one set of vector search nodes, so use one resource for each datacenter. " +
			"A change of `node_count` or `node_type` changes the nodes in place. " +
			"A destroy removes the vector search nodes and keeps the cluster. " +
			"If a change fails and leaves no ACTIVE node, the next plan replaces the resource. " +
			"The `scylladbcloud_cluster` resource does not create vector search nodes, so use this resource also for a new cluster. " +
			"A free trial cluster accepts only 1 node of a free tier type, and does not accept a change of the nodes.",

		CreateContext: resourceVectorSearchCreate,
		ReadContext:   resourceVectorSearchRead,
		UpdateContext: resourceVectorSearchUpdate,
		DeleteContext: resourceVectorSearchDelete,

		Importer: &schema.ResourceImporter{
			StateContext: resourceVectorSearchImport,
		},

		CustomizeDiff: checkPlan,

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(vectorSearchTimeout),
			Update: schema.DefaultTimeout(vectorSearchTimeout),
			Delete: schema.DefaultTimeout(vectorSearchTimeout),
		},

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Cluster ID. Changing it replaces the vector search nodes.",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeInt,
			},
			"datacenter": {
				Description:           "Name of the cluster datacenter, for example `AWS_US_EAST_1`. Changing it replaces the vector search nodes.",
				Required:              true,
				ForceNew:              true,
				Type:                  schema.TypeString,
				DiffSuppressFunc:      schemautils.SuppressCaseDiff,
				DiffSuppressOnRefresh: true,
			},
			"node_count": {
				Description:  "Number of vector search nodes in the datacenter, at least 1. ScyllaDB Cloud spreads them evenly across the availability zones of the datacenter, and refuses a number above its limit.",
				Required:     true,
				Type:         schema.TypeInt,
				ValidateFunc: validation.IntAtLeast(1),
			},
			"node_type": {
				Description:           "Instance type of the vector search nodes, for example `r7g.large`. Vector search nodes have their own instance types, which are different from the instance types of the cluster nodes. The `scylladbcloud_vector_search_node_types` data source lists them. A change replaces the nodes one at a time. If ScyllaDB Cloud no longer offers the type of the nodes, the plan shows a change to the configured type. When the nodes have more than one type, for example after a failed change, it shows all the types, separated by commas, and the plan changes all nodes to the configured type.",
				Required:              true,
				Type:                  schema.TypeString,
				DiffSuppressFunc:      schemautils.SuppressCaseDiff,
				DiffSuppressOnRefresh: true,
			},
			"datacenter_id": {
				Description: "Datacenter ID.",
				Computed:    true,
				Type:        schema.TypeInt,
			},
		},
	}
}

// checkPlan checks the datacenter and the node type of a new resource, and a
// new node type of an existing resource. It does no check when the plan does
// not know the values. See datacenter.Planned. For an existing resource with
// node_count 0, it plans a replace, see replaceEmpty. A change of cluster_id
// or datacenter already replaces the resource, and replaceEmpty reads the old
// datacenter, so then it does not run.
func checkPlan(ctx context.Context, d *schema.ResourceDiff, meta any) error {
	if d.Id() != "" {
		replaced := d.HasChange("cluster_id") || d.HasChange("datacenter")
		if oldCount, _ := d.GetChange("node_count"); oldCount.(int) == 0 && !replaced {
			if err := replaceEmpty(ctx, d, meta.(*scylla.Client)); err != nil {
				return err
			}
		} else if !d.HasChange("node_type") {
			return nil
		}
	}
	dc, err := datacenter.Planned(ctx, d, meta)
	if err != nil || dc == nil || !d.NewValueKnown("node_type") {
		return err
	}
	_, err = findInstance(ctx, meta.(*scylla.Client), dc, d.Get("node_type").(string))
	return err
}

// replaceEmpty plans a replace of a resource with no ACTIVE node. The
// destroy removes no node, because the API deletes only ACTIVE nodes. It
// clears the vector search flag of a failed install or delete, and the
// create then makes the nodes on the normal install path. While a change is
// queued or runs, the nodes can still come, so the plan fails instead.
//
// It reads the nodes again after the check of the requests, because a change
// can complete after the refresh. Then the nodes are ACTIVE, and a replace
// would delete them. The plan then shows an update from node_count 0, and
// the apply sends one resize, which changes nothing on most clusters and
// fails on a free trial cluster. The next refresh repairs the state.
func replaceEmpty(ctx context.Context, d *schema.ResourceDiff, c *scylla.Client) error {
	clusterID, dcID := int64(d.Get("cluster_id").(int)), int64(d.Get("datacenter_id").(int))
	busy, err := c.VectorSearchChangeInProgress(ctx, clusterID)
	switch {
	case err != nil:
		return fmt.Errorf("cannot read the requests of cluster %d: %w", clusterID, err)
	case busy:
		return fmt.Errorf("vector search %s has no ACTIVE node, and a change of the vector search nodes of cluster %d is in progress. Wait until it completes. Then try again",
			d.Id(), clusterID)
	}
	vs, err := c.GetVectorSearch(ctx, clusterID, dcID)
	switch {
	case err != nil:
		return fmt.Errorf("cannot read vector search %s: %w", d.Id(), err)
	case len(vs.ActiveNodes()) > 0:
		return nil
	}
	return d.ForceNew("node_count")
}

// listInstances returns the vector search instance types of the region of
// dc.
func listInstances(ctx context.Context, c *scylla.Client, dc *model.Datacenter) ([]model.CloudProviderInstance, error) {
	instances, err := c.ListVectorSearchInstances(ctx, dc.CloudProviderID, dc.RegionID)
	if err != nil {
		return nil, fmt.Errorf("cannot read the vector search instance types of datacenter %s: %w", dc.Name, err)
	}
	return instances, nil
}

// findInstance returns the vector search instance type with the name
// nodeType in the region of dc.
func findInstance(ctx context.Context, c *scylla.Client, dc *model.Datacenter, nodeType string) (*model.CloudProviderInstance, error) {
	instances, err := listInstances(ctx, c, dc)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(instances, func(it model.CloudProviderInstance) bool {
		return strings.EqualFold(it.ExternalID, nodeType)
	})
	if i < 0 {
		names := make([]string, 0, len(instances))
		for _, it := range instances {
			names = append(names, it.ExternalID)
		}
		return nil, diagerr.Config(fmt.Errorf("unknown vector search node type %q for datacenter %s, expected one of: %s",
			nodeType, dc.Name, strings.Join(names, ", ")))
	}
	return &instances[i], nil
}

func resourceVectorSearchCreate(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	var (
		c         = meta.(*scylla.Client)
		clusterID = int64(d.Get("cluster_id").(int))
		dcName    = d.Get("datacenter").(string)
	)

	const failed = "Cannot create vector search nodes in datacenter %s of cluster %d"

	dc, err := datacenter.Lookup(ctx, c, clusterID, dcName)
	if err != nil {
		return diagerr.Errorf(err, failed, dcName, clusterID)
	}

	instance, err := findInstance(ctx, c, dc, d.Get("node_type").(string))
	if err != nil {
		return diagerr.Errorf(err, failed, dcName, clusterID)
	}

	body := model.VectorSearchRequest{
		NodeCount:      d.Get("node_count").(int),
		InstanceTypeID: instance.ID,
	}
	// The create never deletes nodes: they can belong to another resource or
	// to an install that is in progress.
	req, err := c.InstallVectorSearch(ctx, clusterID, dc.ID, body)
	switch {
	case scylla.IsVectorSearchInstalledErr(err):
		return diagerr.WithAction(err,
			fmt.Sprintf(`Import the vector search nodes with "terraform import" and the ID %d/%s, or remove them. Then try again.`, clusterID, dc.Name),
			failed, dcName, clusterID)
	case scylla.IsVectorSearchEnabledErr(err):
		return diagerr.WithAction(err,
			"A change of the vector search nodes of this datacenter can be in progress. Wait until it completes. Then try again. "+
				"If no change is in progress, contact ScyllaDB Cloud support.",
			failed, dcName, clusterID)
	case err != nil:
		return diagerr.Errorf(err, failed, dcName, clusterID)
	}

	d.SetId(resourceID(clusterID, dc.Name))
	if err := schemautils.Set(d, "datacenter_id", dc.ID); err != nil {
		return diagerr.Internal(err)
	}

	if err := c.AwaitClusterRequest(ctx, req.ID); err != nil {
		return diagerr.Errorf(err, "Cannot install the vector search nodes in datacenter %s of cluster %d", dc.Name, clusterID)
	}
	return resourceVectorSearchRead(ctx, d, meta)
}

// resourceID returns the ID of the resource, which is also its import ID.
func resourceID(clusterID int64, dcName string) string {
	return fmt.Sprintf("%d/%s", clusterID, dcName)
}

// parseID returns the cluster ID and the datacenter name of the resource ID
// id.
func parseID(id string) (int64, string, error) {
	clusterIDStr, dcName, ok := strings.Cut(id, "/")
	clusterID, err := strconv.ParseInt(clusterIDStr, 10, 64)
	if !ok || err != nil || dcName == "" {
		return 0, "", fmt.Errorf("the ID %q does not have the format <cluster_id>/<datacenter>, for example 123/AWS_US_EAST_1", id)
	}
	return clusterID, dcName, nil
}

// errGone means that the vector search nodes are gone: the cluster or the
// datacenter is deleted, or no node is left and the datacenter does not have
// the vector search flag.
var errGone = errors.New("the vector search nodes are gone")

// isClusterOrDCGone reports whether err shows that the cluster or the
// datacenter is deleted, or that a delete of the cluster is in progress. A
// cluster delete also deletes its vector search nodes. The API answers
// 0420004 for a datacenter ID that it does not have. It sends these errors
// with HTTP status 200, so an HTTP 404 does not show a deleted object.
func isClusterOrDCGone(err error) bool {
	return scylla.ClusterDeleteStateOf(nil, err) != scylla.ClusterNotDeleted || scylla.IsDatacenterNotFoundErr(err)
}

// readVectorSearch returns the datacenter dcID of cluster clusterID and its
// vector search nodes, or errGone. The API has no nodes for a deleted
// datacenter.
//
// A datacenter with no nodes but with the vector search flag stays in the
// state: an install or a delete failed, and only a delete clears the flag.
// Then the plan replaces the resource, see checkPlan.
func readVectorSearch(ctx context.Context, c *scylla.Client, clusterID, dcID int64) (*model.Datacenter, *model.VectorSearch, error) {
	vs, err := c.GetVectorSearch(ctx, clusterID, dcID)
	if err == nil && !vs.HasNodes() {
		var enabled bool
		enabled, err = c.VectorSearchEnabled(ctx, clusterID, dcID)
		if err == nil && !enabled {
			return nil, nil, errGone
		}
	}
	switch {
	case isClusterOrDCGone(err):
		return nil, nil, errGone
	case err != nil:
		return nil, nil, err
	}

	dc, err := activeDatacenter(ctx, c, clusterID, dcID)
	if err != nil {
		return nil, nil, err
	}
	return dc, vs, nil
}

// activeDatacenter returns the datacenter dcID of cluster clusterID. It
// reads the list of the datacenters, because only the list has the region.
// The list has only the ACTIVE datacenters.
func activeDatacenter(ctx context.Context, c *scylla.Client, clusterID, dcID int64) (*model.Datacenter, error) {
	dcs, err := c.ListDataCenters(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("cannot read the datacenters of cluster %d: %w", clusterID, err)
	}
	i := slices.IndexFunc(dcs, func(dc model.Datacenter) bool { return dc.ID == dcID })
	if i < 0 {
		return nil, fmt.Errorf("datacenter %d of cluster %d is not ACTIVE", dcID, clusterID)
	}
	return &dcs[i], nil
}

// stateIDs returns the cluster ID and the datacenter ID of the state of d.
func stateIDs(d *schema.ResourceData) (clusterID, dcID int64, diags diag.Diagnostics) {
	clusterID, dcID = int64(d.Get("cluster_id").(int)), int64(d.Get("datacenter_id").(int))
	if clusterID == 0 || dcID == 0 {
		return 0, 0, diagerr.WithAction(nil, diagerr.Support, "The state of vector search %s has no cluster_id or datacenter_id", d.Id())
	}
	return clusterID, dcID, nil
}

func resourceVectorSearchRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, dcID, diags := stateIDs(d)
	if diags != nil {
		return diags
	}

	const failed = "Cannot read vector search %s"

	dc, vs, err := readVectorSearch(ctx, c, clusterID, dcID)
	switch {
	case errors.Is(err, errGone):
		d.SetId("")
		return nil
	case err != nil:
		return diagerr.Errorf(err, failed, d.Id())
	}

	// The API counts only the ACTIVE nodes when it resizes. A node that is
	// QUEUED or INACTIVE does not count, so node_count must not count it.
	active := vs.ActiveNodes()
	nodeType, err := nodeTypeOf(ctx, c, dc, active, d.Get("node_type").(string))
	if err != nil {
		return diagerr.Errorf(err, failed, d.Id())
	}

	s := schemautils.NewSetter(d)
	s.Set("cluster_id", clusterID)
	s.Set("datacenter_id", dcID)
	s.Set("datacenter", dc.Name)
	s.Set("node_count", len(active))
	s.Set("node_type", nodeType)
	return diagerr.Internal(s.Err())
}

// nodeTypeOf returns the instance type of the nodes. When the nodes have
// more than one type, for example after a failed resize, it returns all the
// types, separated by commas. That value is not a type, so each plan
// changes the nodes to the configured type until all nodes have it. It
// returns current when there are no nodes, or when all nodes have that type
// in any letter case.
func nodeTypeOf(ctx context.Context, c *scylla.Client, dc *model.Datacenter, nodes []model.VectorSearchNode, current string) (string, error) {
	if len(nodes) == 0 {
		return current, nil
	}
	instances, err := listInstances(ctx, c, dc)
	if err != nil {
		return "", err
	}

	var names []string
	for _, n := range nodes {
		name := fmt.Sprintf("instance type ID %d", n.InstanceTypeID)
		if i := slices.IndexFunc(instances, func(it model.CloudProviderInstance) bool { return it.ID == n.InstanceTypeID }); i >= 0 {
			name = instances[i].ExternalID
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 1 && strings.EqualFold(names[0], current) {
		return current, nil
	}
	slices.Sort(names)
	return strings.Join(names, ", "), nil
}

func resourceVectorSearchUpdate(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, dcID, diags := stateIDs(d)
	if diags != nil {
		return diags
	}

	const failed = "Cannot resize vector search %s"

	dc, err := activeDatacenter(ctx, c, clusterID, dcID)
	if err != nil {
		return diagerr.Errorf(err, failed, d.Id())
	}
	instance, err := findInstance(ctx, c, dc, d.Get("node_type").(string))
	if err != nil {
		return diagerr.Errorf(err, failed, d.Id())
	}

	// The API needs both values in each resize.
	req, err := c.ResizeVectorSearch(ctx, clusterID, dcID, model.VectorSearchRequest{
		NodeCount:      d.Get("node_count").(int),
		InstanceTypeID: instance.ID,
	})
	if err != nil {
		return diagerr.Errorf(err, failed, d.Id())
	}
	if err := c.AwaitClusterRequest(ctx, req.ID); err != nil {
		return diagerr.Errorf(err, failed, d.Id())
	}
	return resourceVectorSearchRead(ctx, d, meta)
}

func resourceVectorSearchDelete(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, dcID, diags := stateIDs(d)
	if diags != nil {
		return diags
	}

	const failed = "Cannot delete vector search %s"

	req, err := c.DeleteVectorSearch(ctx, clusterID, dcID)
	switch {
	case isClusterOrDCGone(err):
		return nil
	case err != nil:
		return diagerr.Errorf(err, failed, d.Id())
	}
	if err := c.AwaitClusterRequest(ctx, req.ID); err != nil {
		return diagerr.Errorf(err, failed, d.Id())
	}
	return nil
}

func resourceVectorSearchImport(ctx context.Context, d *schema.ResourceData, meta any) ([]*schema.ResourceData, error) {
	c := meta.(*scylla.Client)

	clusterID, dcName, err := parseID(d.Id())
	if err != nil {
		return nil, err
	}

	dc, err := datacenter.Lookup(ctx, c, clusterID, dcName)
	if err != nil {
		return nil, err
	}

	d.SetId(resourceID(clusterID, dc.Name))
	s := schemautils.NewSetter(d)
	s.Set("cluster_id", clusterID)
	s.Set("datacenter", dc.Name)
	s.Set("datacenter_id", dc.ID)
	if err := s.Err(); err != nil {
		return nil, err
	}
	return []*schema.ResourceData{d}, nil
}
