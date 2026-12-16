package vpcpeering

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/datacenter"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const (
	vpcPeeringRetryTimeout    = 40 * time.Minute
	vpcPeeringDeleteTimeout   = 90 * time.Minute
	vpcPeeringRetryDelay      = 5 * time.Second
	vpcPeeringRetryMinTimeout = 3 * time.Second
)

// validatePeerCIDRBlock checks an item of peer_cidr_blocks as the API does:
// it splits the joined items at commas and parses each non-empty part as a
// CIDR block.
func validatePeerCIDRBlock(v any, k string) ([]string, []error) {
	s, _ := v.(string)
	for part := range strings.SplitSeq(s, ",") {
		if part == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(part); err != nil {
			return nil, []error{fmt.Errorf("expected %q to be a CIDR block, got %q", k, part)}
		}
	}
	return nil, nil
}

func ResourceVPCPeering() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceVPCPeeringCreate,
		ReadContext:   resourceVPCPeeringRead,
		UpdateContext: resourceVPCPeeringUpdate,
		DeleteContext: resourceVPCPeeringDelete,

		Importer: &schema.ResourceImporter{
			StateContext: resourceVPCPeeringImport,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(vpcPeeringRetryTimeout),
			Update: schema.DefaultTimeout(vpcPeeringRetryTimeout),
			Delete: schema.DefaultTimeout(vpcPeeringDeleteTimeout),
		},

		ValidateRawResourceConfigFuncs: []schema.ValidateRawResourceConfigFunc{warnDefaultCIDR},

		CustomizeDiff: customdiff.All(planAllowCQL, resourceVPCPeeringCustomizeDiff, planCIDRChange),

		SchemaVersion: 1,

		StateUpgraders: []schema.StateUpgrader{
			{
				Version: 0,
				Type:    resourceVPCPeeringV0().CoreConfigSchema().ImpliedType(),
				Upgrade: resourceVPCPeeringUpgradeV0,
			},
		},

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Cluster ID. Changing it replaces the peering.",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeInt,
			},
			"datacenter": {
				Description:           "Cluster datacenter name, in any letter case. Changing it to another datacenter replaces the peering.",
				Required:              true,
				ForceNew:              true,
				Type:                  schema.TypeString,
				DiffSuppressFunc:      schemautils.SuppressCaseDiff,
				DiffSuppressOnRefresh: true,
			},
			"peer_vpc_id": {
				Description: "Peer VPC ID",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeString,
			},
			"peer_cidr_blocks": {
				Description:      "Peer VPC CIDR block list, not empty. Always set it: it is required for AWS, and v2.0.0 will require it for GCP too. Until then, a GCP peering without it gets the auto mode subnet range of `peer_region`, which is wrong for a network with other ranges. This default needs a `peer_region` and a `cluster_id` that the plan knows, and a region for which the provider has a default CIDR block. If one of these is missing, the plan fails, and so does `terraform destroy`, which then needs `-refresh=false`. If the original private cluster was deleted and only public clusters still use its network, check in AWS or GCP that the peering is gone after destroy. The order of the blocks is not a change. When `allow_cql` is true and the peer side accepted the peering, a change updates the peering in place, and the connection stays up. When `allow_cql` is false, or the peer side did not accept the peering, a change replaces the peering.",
				Optional:         true,
				Computed:         true,
				MinItems:         1,
				Type:             schema.TypeList,
				DiffSuppressFunc: suppressCIDROrder,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validation.ToDiagFunc(validatePeerCIDRBlock),
				},
			},
			"peer_region": {
				Description:           "Peer VPC region, in any letter case. For AWS, any AWS region, including regions where ScyllaDB Cloud does not deploy clusters; an opt-in region must be enabled in the peer AWS account. For GCP, it is used only to pick the default `peer_cidr_blocks`, but a change still replaces the peering.",
				Required:              true,
				ForceNew:              true,
				Type:                  schema.TypeString,
				DiffSuppressFunc:      schemautils.SuppressCaseDiff,
				DiffSuppressOnRefresh: true,
			},
			"peer_account_id": {
				Description: "Peer Account ID",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeString,
			},
			"allow_cql": {
				Description: "Whether to allow CQL traffic. A new peering allows it if the configuration does not set this argument. Changing it replaces the peering.",
				Optional:    true,
				// Computed and not a default of true: peerings made before
				// the API stored this flag, and peerings made without it,
				// have false. A default would replace them.
				Computed: true,
				ForceNew: true,
				Type:     schema.TypeBool,
			},
			"vpc_peering_id": {
				Description: "Cluster VPC Peering ID",
				Computed:    true,
				Type:        schema.TypeInt,
			},
			"connection_id": {
				Description: "VPC peering connection id",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"network_link": {
				Description: "(GCP) Cluster VPC network self_link",
				Computed:    true,
				Type:        schema.TypeString,
			},
		},
	}
}

func resourceVPCPeeringCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c                        = meta.(*scylla.Client)
		pr                       = strings.ToLower(d.Get("peer_region").(string))
		dcName                   = d.Get("datacenter").(string)
		cidrBlocks, cidrBlocksOK = d.GetOk("peer_cidr_blocks")
		r                        = &model.VPCPeeringRequest{
			AllowCQL: d.Get("allow_cql").(bool),
			VPC:      d.Get("peer_vpc_id").(string),
			Owner:    d.Get("peer_account_id").(string),
		}
		clusterID = d.Get("cluster_id").(int)
		p         *scylla.CloudProvider
	)

	const failed = "Cannot create a VPC peering for cluster %d"

	dc, err := datacenter.Lookup(ctx, c, int64(clusterID), dcName)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	r.DatacenterID = dc.ID

	if p = c.Meta.ProviderByID(dc.CloudProviderID); p == nil {
		return diagerr.WithAction(fmt.Errorf("the provider does not know cloud provider ID %d of the datacenter", dc.CloudProviderID),
			diagerr.Support, failed, clusterID)
	}

	// GCP networks are global: the API ignores the region of a GCP peering,
	// and the provider uses it only to pick the default CIDR block.
	isGCP := strings.EqualFold(p.CloudProvider.Name, "GCP")
	if !isGCP {
		r.Region, r.RegionID = awsPeerRegion(p, pr)
	}

	if !cidrBlocksOK {
		if !isGCP {
			return diagerr.Errorf(diagerr.Config(fmt.Errorf(`"peer_cidr_blocks" is required for %q cloud`, p.CloudProvider.Name)),
				failed, clusterID)
		}

		cidr, ok := c.Meta.GCPBlocks[pr]
		if !ok {
			return diagerr.Errorf(noDefaultCIDRError(pr), failed, clusterID)
		}

		cidrBlocks = []any{cidr}
	}

	cidrList, err := schemautils.ConvertListToConcrete[string](cidrBlocks)
	if err != nil {
		return diagerr.Internal(err)
	}

	// TODO: Use appropriate API field type that supports multiple CIDR blocks
	// once that is done done there's no need to join the CIDR blocks into a string.
	r.CidrBlock = strings.Join(cidrList, ",")

	if r.DatacenterID == 0 {
		return diagerr.WithAction(fmt.Errorf("the API sent ID 0 for datacenter %q", dcName), diagerr.Support, failed, clusterID)
	}

	vp, err := c.CreateClusterVPCPeering(ctx, int64(clusterID), r)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	d.SetId(vp.ExternalID)

	s := schemautils.NewSetter(d)
	s.Set("vpc_peering_id", vp.ID)
	s.Set("connection_id", vp.ExternalID)
	s.Set("network_link", vp.NetworkLink())
	s.Set("peer_cidr_blocks", cidrList)
	return diagerr.Internal(s.Err())
}

func resourceVPCPeeringRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c      = meta.(*scylla.Client)
		connID = d.Id()
		p      *scylla.CloudProvider

		// stateClusterID is 0 on import.
		stateClusterID = int64(d.Get("cluster_id").(int))
	)

	readFailed := fmt.Sprintf("Cannot read VPC peering %q", connID)

	l, err := listPeeringClusters(ctx, c, stateClusterID)
	if err != nil {
		return diagerr.Errorf(err, "%s", readFailed)
	}

	// The cluster of the peering can be listed without an ACTIVE datacenter
	// too. Removing the peering from the state is safe only when its cluster
	// was read or is gone.
	if len(l.state) > 0 && l.state[0].DCCount == 0 {
		return retryDiag(stateClusterID, readFailed,
			fmt.Errorf("cluster %d of the peering has no ACTIVE datacenter, so the API cannot read it", stateClusterID))
	}

	cluster, vpcPeering, err := findPeering(ctx, c, l.state, connID)
	if err == nil && cluster == nil {
		cluster, vpcPeering, err = findPeering(ctx, c, l.others, connID)
	}
	if err != nil {
		return diagerr.Errorf(err, "%s", readFailed)
	}

	if skipped := l.skipped(); cluster == nil && skipped != "" {
		return retryDiag(stateClusterID, readFailed,
			fmt.Errorf("the provider did not find the peering, but it cannot read clusters that can list it (%s)", skipped))
	}

	if cluster == nil {
		// The peering or its cluster was deleted.
		d.SetId("")
		return nil
	}

	// Taking the peering from another cluster would change cluster_id, which
	// replaces the peering, and removing it from the state would leave it in
	// the cloud.
	if stateClusterID != 0 && cluster.ID != stateClusterID {
		// The list has no ID for a cluster the API could not read, so such a
		// cluster can be the cluster of the state, and still list the peering.
		if len(l.state) == 0 && l.unreadable > 0 {
			return retryDiag(stateClusterID, readFailed,
				fmt.Errorf("cluster %d lists the peering, but the list of clusters does not have cluster %d of the state, "+
					"and the API cannot read %d of the clusters of the account", cluster.ID, stateClusterID, l.unreadable))
		}

		return importDiag(readFailed,
			fmt.Errorf("cluster %d of the state does not list the peering, but cluster %d lists it", stateClusterID, cluster.ID),
			fmt.Sprintf("To manage the peering through cluster %d, remove it from the state and import it again.", cluster.ID))
	}

	if p = c.Meta.ProviderByID(cluster.CloudProviderID); p == nil {
		return diagerr.WithAction(fmt.Errorf("the provider does not know cloud provider ID %d of cluster %d", cluster.CloudProviderID, cluster.ID),
			diagerr.Support, "%s", readFailed)
	}

	// Keep the configured region when the API returns none, as for a GCP peering.
	s := schemautils.NewSetter(d)
	if region := peerRegionName(p, vpcPeering); region != "" {
		s.Set("peer_region", region)
	}

	s.Set("datacenter", cluster.Datacenter.Name)
	s.Set("peer_vpc_id", vpcPeering.VPCID)
	s.Set("peer_account_id", vpcPeering.OwnerID)
	s.Set("vpc_peering_id", vpcPeering.ID)
	s.Set("connection_id", vpcPeering.ExternalID)
	s.Set("cluster_id", cluster.ID)
	s.Set("network_link", vpcPeering.NetworkLink())
	s.Set("allow_cql", vpcPeering.AllowCQL)
	s.Set("peer_cidr_blocks", vpcPeering.CIDRList)
	return diagerr.Internal(s.Err())
}

// resourceVPCPeeringUpdate sends the CIDR blocks, the only field that a
// change does not replace. The plan replaces a peering in a status that the
// API does not update, except PROVISIONING, which soon becomes ACTIVE. The
// status can change between plan and apply, so the update checks it again
// and tells what to do.
func resourceVPCPeeringUpdate(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	var (
		c         = meta.(*scylla.Client)
		clusterID = int64(d.Get("cluster_id").(int))
		peerID    = int64(d.Get("vpc_peering_id").(int))
	)

	const failed = "Cannot update VPC peering %q of cluster %d"

	cidrs, err := schemautils.ConvertListToConcrete[string](d.Get("peer_cidr_blocks"))
	if err != nil {
		return diagerr.Internal(err)
	}

	// The SDK stores the planned values of a failed update. When the API
	// surely did not change the CIDR blocks, the state keeps the old ones, so
	// that a plan with -refresh=false still shows the change.
	keepOld := func(diags diag.Diagnostics) diag.Diagnostics {
		old, _ := d.GetChange("peer_cidr_blocks")
		return append(diags, diagerr.Internal(schemautils.Set(d, "peer_cidr_blocks", old))...)
	}

	vp, err := c.GetClusterVPCPeering(ctx, clusterID, peerID)
	if err != nil {
		return keepOld(diagerr.Errorf(err, failed, d.Id(), clusterID))
	}
	if !cidrsUpdatable(vp.Status) {
		action := "Accept the peering in the peer account and apply again, or replace the peering with `terraform apply -replace`."
		if vp.Status == statusProvisioning {
			action = "Apply again in a few minutes, when the peering is ACTIVE."
		}
		return keepOld(diagerr.WithAction(
			fmt.Errorf("the peering has status %s, and the API changes the CIDR blocks only of an ACTIVE or INACTIVE peering", vp.Status),
			action, failed, d.Id(), clusterID))
	}

	if err := c.UpdateClusterVPCPeeringCIDRs(ctx, clusterID, peerID, cidrs); err != nil {
		diags := keepOld(diagerr.Errorf(err, failed, d.Id(), clusterID))
		if !scylla.MayHaveRun(err) {
			return diags
		}
		// The API can refuse the update with HTTP 200, or fail after it
		// changed a part of the peering. A read that succeeds sets the blocks
		// of the API. A read that fails keeps the old blocks.
		return append(diags, resourceVPCPeeringRead(ctx, d, meta)...)
	}

	return resourceVPCPeeringRead(ctx, d, meta)
}

// peeringClusters is the cluster list of the account, as a peering lookup
// sees it.
type peeringClusters struct {
	// state holds the cluster in cluster_id, when the list has it.
	state []model.ClusterSummary
	// others holds the other clusters that can be read.
	others []model.ClusterSummary
	// unreadable counts the entries the API could not read. The list has no
	// ID for them.
	unreadable int
	// noDC holds the IDs of the other clusters without an ACTIVE datacenter,
	// which cannot be read either.
	noDC []int64
}

// listPeeringClusters lists the clusters of the account. All the clusters of
// a shared network list its peerings, so a lookup looks in the cluster in
// cluster_id first. stateClusterID is 0 on import.
func listPeeringClusters(ctx context.Context, c *scylla.Client, stateClusterID int64) (*peeringClusters, error) {
	clusters, unreadable, err := c.ListClusters(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot read the clusters of the account: %w", err)
	}

	l := &peeringClusters{unreadable: unreadable}
	for _, cl := range clusters {
		switch {
		case cl.ID == stateClusterID:
			l.state = append(l.state, cl)
		case cl.DCCount == 0:
			// The API counts only ACTIVE datacenters, and reading a cluster
			// without one fails. A cluster whose create failed early never
			// gets one.
			l.noDC = append(l.noDC, cl.ID)
		default:
			l.others = append(l.others, cl)
		}
	}

	return l, nil
}

// skipped lists the clusters that a lookup could not read, although they may
// list the peering, or returns "" when it read them all. It names the
// clusters without an ACTIVE datacenter, and counts the entries the API could
// not read, as the list has no ID for them.
func (l *peeringClusters) skipped() string {
	var parts []string

	if len(l.noDC) > 0 {
		ids := make([]string, 0, len(l.noDC))
		for _, id := range l.noDC {
			ids = append(ids, strconv.FormatInt(id, 10))
		}
		parts = append(parts, "without an ACTIVE datacenter: "+strings.Join(ids, ", "))
	}

	if l.unreadable > 0 {
		parts = append(parts, fmt.Sprintf("entries the API could not read: %d", l.unreadable))
	}

	return strings.Join(parts, "; ")
}

// findPeering returns the first of clusters that lists the peering connID, and
// that peering, or nil when none does.
func findPeering(ctx context.Context, c *scylla.Client, clusters []model.ClusterSummary, connID string) (*model.Cluster, *model.VPCPeering, error) {
	for i := range clusters {
		cluster, err := c.GetCluster(ctx, clusters[i].ID)
		if err != nil {
			return nil, nil, fmt.Errorf("cannot read cluster %d: %w", clusters[i].ID, err)
		}

		for j := range cluster.VPCPeeringList {
			if strings.EqualFold(cluster.VPCPeeringList[j].ExternalID, connID) {
				return cluster, &cluster.VPCPeeringList[j], nil
			}
		}
	}

	return nil, nil, nil
}

// retryDiag returns an error that keeps the peering in the state. On a
// refresh, its action also names the way out when trying again does not help.
// stateClusterID is 0 on import.
func retryDiag(stateClusterID int64, summary string, cause error) diag.Diagnostics {
	action := "Try again when the API can read the clusters that the error shows."
	if stateClusterID != 0 {
		action += " If the peering was deleted, or Terraform must stop managing it, `terraform state rm` " +
			"removes it from the state. A peering that still exists stays in place."
	}
	return diagerr.WithAction(cause, action, "%s", summary)
}

// importDiag returns an error that asks to import the peering again. Its
// action also tells how an import picks its cluster.
func importDiag(summary string, cause error, action string) diag.Diagnostics {
	return diagerr.WithAction(cause, action+" An import takes the first cluster that lists the peering. "+
		"Check the `cluster_id` that it stores, and the next plan, before you apply.", "%s", summary)
}

// stateRmImport is the action for a state that has no value of an attribute
// that the delete needs.
const stateRmImport = "Remove the peering from the state with `terraform state rm`. Then import it again."

func resourceVPCPeeringDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*scylla.Client)

	v, ok := d.GetOk("vpc_peering_id")
	if !ok {
		return diagerr.WithAction(nil, stateRmImport, "The state of VPC peering %q has no vpc_peering_id", d.Id())
	}
	peerID := int64(v.(int))

	v, ok = d.GetOk("cluster_id")
	if !ok {
		return diagerr.WithAction(nil, stateRmImport, "The state of VPC peering %q has no cluster_id", d.Id())
	}
	clusterID := int64(v.(int))

	r, err := c.DeleteClusterVPCPeering(ctx, clusterID, peerID)
	if err == nil {
		// The API only queues the delete. A replacement to the same VPC
		// fails with 041103 "already peered" until the peering is gone.
		err = c.AwaitClusterRequest(ctx, r.ID)
	}
	switch {
	case err == nil, scylla.IsVPCPeeringNotFoundErr(err):
		return nil
	case scylla.IsDeletedErr(err):
		// The cluster was deleted. A network outlives a deleted cluster
		// while other clusters use it, and so do its peerings.
		return checkPeeringGone(ctx, c, d.Id(), clusterID)
	default:
		return diagerr.Errorf(err, "Cannot delete VPC peering %q of cluster %d", d.Id(), clusterID)
	}
}

// checkPeeringGone returns an error unless a complete search finds that no
// cluster lists the peering connID, whose cluster stateClusterID was
// deleted. After a delete that succeeds, the peering leaves the state.
func checkPeeringGone(ctx context.Context, c *scylla.Client, connID string, stateClusterID int64) diag.Diagnostics {
	failed := fmt.Sprintf("Cannot delete VPC peering %q of cluster %d", connID, stateClusterID)

	l, err := listPeeringClusters(ctx, c, stateClusterID)
	if err != nil {
		return diagerr.Errorf(err, "%s", failed)
	}

	// The list leaves out a deleted cluster. Should it still have the cluster,
	// the search reads it too, and fails when it has no datacenter.
	cluster, _, err := findPeering(ctx, c, append(l.state, l.others...), connID)
	if err != nil {
		return diagerr.Errorf(err, "%s", failed)
	}

	if cluster != nil {
		return importDiag(failed,
			fmt.Errorf("cluster %d of the peering is deleted, but cluster %d still lists the peering", stateClusterID, cluster.ID),
			fmt.Sprintf("To delete the peering through cluster %d, remove it from the state, import it again and destroy it.", cluster.ID))
	}

	if skipped := l.skipped(); skipped != "" {
		return retryDiag(stateClusterID, failed,
			fmt.Errorf("cluster %d of the peering is deleted, but the provider cannot read clusters that can list the peering (%s)",
				stateClusterID, skipped))
	}

	return nil
}

// planAllowCQL plans allow_cql of a new peering as true when the
// configuration does not set it, as the API takes a missing flag as false. An
// existing peering keeps the value of the API.
func planAllowCQL(_ context.Context, d *schema.ResourceDiff, _ any) error {
	if d.Id() != "" || !d.GetRawConfig().GetAttr("allow_cql").IsNull() {
		return nil
	}
	return d.SetNew("allow_cql", true)
}

// planCIDRChange replaces the peering when the API cannot change its CIDR
// blocks in place:
//   - The peering does not allow CQL. The API update adds a firewall rule for
//     each CIDR block, which allows CQL traffic. A new peering without
//     allow_cql gets no firewall rules. An unknown list also replaces such a
//     peering.
//   - The API has the peering in a status that it does not update, for
//     example an AWS peering that the peer account did not accept. Only a
//     plan that changes the CIDR blocks reads the status. PROVISIONING
//     plans an update: it is short and comes after the accept, and a replace
//     of a peering that the user just accepted is the worst result.
func planCIDRChange(ctx context.Context, d *schema.ResourceDiff, meta any) error {
	if d.Id() == "" || !d.HasChange("peer_cidr_blocks") {
		return nil
	}
	if o, n := d.GetChange("peer_cidr_blocks"); d.NewValueKnown("peer_cidr_blocks") && sameCIDRs(o, n) {
		return nil
	}
	if !d.Get("allow_cql").(bool) {
		return d.ForceNew("peer_cidr_blocks")
	}

	// The peering is in the cluster of the state.
	clusterID, _ := d.GetChange("cluster_id")
	peerID, _ := d.GetChange("vpc_peering_id")
	vp, err := meta.(*scylla.Client).GetClusterVPCPeering(ctx, int64(clusterID.(int)), int64(peerID.(int)))
	switch {
	case scylla.IsVPCPeeringNotFoundErr(err):
		return d.ForceNew("peer_cidr_blocks")
	case err != nil:
		return fmt.Errorf("cannot read the status of VPC peering %q: %w", d.Id(), err)
	case !cidrsUpdatable(vp.Status) && vp.Status != statusProvisioning:
		return d.ForceNew("peer_cidr_blocks")
	}
	return nil
}

// statusProvisioning is the short AWS status between the accept and ACTIVE.
const statusProvisioning = "PROVISIONING"

// cidrsUpdatable reports whether the API changes the CIDR blocks of a peering
// in status.
func cidrsUpdatable(status string) bool {
	return status == "ACTIVE" || status == "INACTIVE"
}

// suppressCIDROrder ignores a change in the order of the CIDR blocks only.
// The order has no effect on the routes or the firewall rules.
func suppressCIDROrder(_, _, _ string, d *schema.ResourceData) bool {
	return sameCIDRs(d.GetChange("peer_cidr_blocks"))
}

// sameCIDRs reports whether the lists o and n have the same CIDR blocks, in
// any order.
func sameCIDRs(o, n any) bool {
	return slices.Equal(sortedStrings(o), sortedStrings(n))
}

func sortedStrings(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, e := range l {
		s, _ := e.(string)
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// warnDefaultCIDR warns when the configuration does not set peer_cidr_blocks.
// The default is right only for an auto mode GCP network, and the API does
// not compare it with the peer network. An unknown list is set.
func warnDefaultCIDR(_ context.Context, req schema.ValidateResourceConfigFuncRequest, resp *schema.ValidateResourceConfigFuncResponse) {
	config := req.RawConfig
	if config.IsNull() || !config.IsKnown() || !config.GetAttr("peer_cidr_blocks").IsNull() {
		return
	}

	resp.Diagnostics = append(resp.Diagnostics, diag.Diagnostic{
		Severity: diag.Warning,
		Summary:  "peer_cidr_blocks is not set and will be required in v2.0.0",
		Detail: "AWS peerings already require it. " +
			"For GCP, the provider uses the default range of peer_region in an auto mode network. " +
			"If your network has a different range, the cluster firewall does not allow it. " +
			"Set peer_cidr_blocks to the ranges of your network.",
		AttributePath: cty.GetAttrPath("peer_cidr_blocks"),
	})
}

// resourceVPCPeeringCustomizeDiff plans the default CIDR block of peer_region
// when the configuration does not set peer_cidr_blocks. The plan then shows
// the CIDR blocks of the update or of a replacement. A region without a
// default, as any AWS region, a region known only at apply time, a cluster
// that is not on GCP, or a datacenter that the cluster does not have fails
// the plan before anything is deleted.
func resourceVPCPeeringCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta any) error {
	// The state keeps the CIDR blocks of a removed list, so only the raw
	// configuration tells whether it sets them. An unknown list is set.
	config := d.GetRawConfig()
	if config.IsNull() || !config.GetAttr("peer_cidr_blocks").IsNull() {
		return nil
	}

	// An unknown region replaces the peering, and a create without a
	// default would fail only after the delete.
	if !d.NewValueKnown("peer_region") {
		return errors.New(`"peer_cidr_blocks" is required when "peer_region" is known only at apply time`)
	}

	// The default CIDR blocks come with the deployment metadata. The provider
	// checks that it has the metadata before this function runs.
	c := meta.(*scylla.Client)

	region := strings.ToLower(d.Get("peer_region").(string))

	cidr, ok := c.Meta.GCPBlocks[region]
	if !ok {
		return noDefaultCIDRError(region)
	}

	// The plan checks a new peering against the API, and also an update to
	// the default, which must not put a GCP range on an AWS peering.
	// Terraform plans the new peering of a replacement again, without the
	// prior state. A plan without changes does not depend on the API.
	if old, _ := d.GetChange("peer_cidr_blocks"); d.Id() == "" || !sameCIDRs(old, []any{cidr}) {
		if err := requireGCPDatacenter(ctx, d, c); err != nil {
			return err
		}
	}

	return d.SetNew("peer_cidr_blocks", []string{cidr})
}

// requireGCPDatacenter fails unless the cluster of the peering is on GCP, as
// a peer_region is any string for AWS, and has the datacenter of the peering.
// A datacenter known only at apply time is left to the create. An
// unknown cluster_id fails: it can still be the cluster of the existing
// peering, as when a data source reads it only at apply time, and the plan
// then replaces that peering.
func requireGCPDatacenter(ctx context.Context, d *schema.ResourceDiff, c *scylla.Client) error {
	if !d.NewValueKnown("cluster_id") {
		return errors.New(`"peer_cidr_blocks" is required when "cluster_id" is known only at apply time`)
	}

	clusterID := d.Get("cluster_id").(int)

	dcs, err := c.ListDataCenters(ctx, int64(clusterID))
	if err != nil {
		return fmt.Errorf("error reading the datacenters of cluster %d: %w", clusterID, err)
	}
	if len(dcs) == 0 {
		return fmt.Errorf("cluster %d has no ACTIVE datacenter", clusterID)
	}

	// All datacenters of a cluster are on the same cloud.
	dc := &dcs[0]
	if d.NewValueKnown("datacenter") {
		name := d.Get("datacenter").(string)
		if dc = datacenter.Find(dcs, name); dc == nil {
			return fmt.Errorf("unable to find %q datacenter", name)
		}
	}

	p := c.Meta.ProviderByID(dc.CloudProviderID)
	if p == nil {
		return fmt.Errorf("unable to find cloud provider with id=%d", dc.CloudProviderID)
	}
	if !strings.EqualFold(p.CloudProvider.Name, "GCP") {
		return fmt.Errorf(`"peer_cidr_blocks" is required: cluster %d is on %s`, clusterID, p.CloudProvider.Name)
	}

	return nil
}

func noDefaultCIDRError(region string) error {
	return diagerr.Config(fmt.Errorf(`"peer_cidr_blocks" is required: the provider has no default CIDR block for %q`, region))
}

// resourceVPCPeeringImport imports a peering by its connection ID. The API
// returns no region for a GCP peering, so a GCP import ID also takes the
// peer region: "<connection_id>,<peer_region>".
func resourceVPCPeeringImport(ctx context.Context, d *schema.ResourceData, meta any) ([]*schema.ResourceData, error) {
	importID := d.Id()

	// A space kept in peer_region would differ from the configured region
	// and replace the peering on the next plan.
	connID, region, hasRegion := strings.Cut(importID, ",")
	connID, region = strings.TrimSpace(connID), strings.TrimSpace(region)
	if connID == "" || (hasRegion && (region == "" || strings.Contains(region, ","))) {
		return nil, fmt.Errorf(`invalid import ID %q, use "<connection_id>" or "<connection_id>,<peer_region>"`, importID)
	}

	d.SetId(connID)
	if hasRegion {
		if err := schemautils.Set(d, "peer_region", region); err != nil {
			return nil, err
		}
	}

	if diags := resourceVPCPeeringRead(ctx, d, meta); diags.HasError() {
		return nil, fmt.Errorf("%s: %s", diags[0].Summary, diags[0].Detail)
	}

	if d.Id() == "" {
		return nil, fmt.Errorf("VPC peering %q not found", connID)
	}

	if d.Get("peer_region").(string) == "" {
		return nil, fmt.Errorf(`the API returns no region for VPC peering %q, import it as "%s,<peer_region>"`, connID, connID)
	}

	return []*schema.ResourceData{d}, nil
}

// resourceVPCPeeringUpgradeV0 moves the CIDR blocks of peer_cidr_block to
// peer_cidr_blocks. A state of provider 1.4 can have both: then the read set
// peer_cidr_block to the first block only, and peer_cidr_blocks has all.
func resourceVPCPeeringUpgradeV0(ctx context.Context, rawState map[string]interface{}, meta interface{}) (map[string]interface{}, error) {
	cidr, ok := rawState["peer_cidr_block"].(string)
	if !ok {
		return rawState, nil
	}
	if blocks, _ := rawState["peer_cidr_blocks"].([]any); len(blocks) == 0 {
		rawState["peer_cidr_blocks"] = split(cidr, ",")
	}
	delete(rawState, "peer_cidr_block")

	return rawState, nil
}

// awsPeerRegion returns the region name and ID to send for an AWS peering.
// The ID is set only for a region where ScyllaDB Cloud deploys clusters, so
// an API that does not read the name yet still gets the region. The API
// validates any other name.
func awsPeerRegion(p *scylla.CloudProvider, name string) (string, int64) {
	r := p.RegionByName(name)
	if r == nil {
		return name, 0
	}

	return r.ExternalID, r.ID
}

// peerRegionName returns the peer region of a peering read from the API: its
// name, or the region of its ID from an API that does not return the name.
// It is empty when the API returns neither.
func peerRegionName(p *scylla.CloudProvider, vp *model.VPCPeering) string {
	if vp.Region != "" {
		return vp.Region
	}
	if vp.RegionID == 0 {
		return ""
	}

	if r := p.RegionByID(vp.RegionID); r != nil {
		return r.ExternalID
	}
	return ""
}

func split(s, sep string) (x []any) {
	for _, v := range strings.Split(s, sep) {
		if v := strings.TrimSpace(v); v != "" {
			x = append(x, v)
		}
	}
	return x
}
