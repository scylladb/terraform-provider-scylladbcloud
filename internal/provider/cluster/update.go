package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func resourceClusterUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	// The update reads the cluster at the end, which writes the real value to
	// the state. So the check must come first.
	warns := replicationFactorUnknownWarning(d)

	scyllaClient := meta.(*scylla.Client)
	applied := false
	for i, step := range clusterUpdateSteps {
		if !d.HasChanges(step.fields...) {
			continue
		}
		applied = true
		diags := step.apply(ctx, d, scyllaClient)
		warns = append(warns, diags...)
		if diags.HasError() {
			return append(warns, keepOldValues(d, clusterUpdateSteps[i+1:])...)
		}
	}

	// When no step ran, the update did not call the API, so it does not read
	// the cluster. For example, backup_retention_days changes only in the
	// state, and the delete reads it from there.
	if !applied {
		return warns
	}
	return append(warns, resourceClusterRead(ctx, d, meta)...)
}

// clusterUpdateStep sends a change of fields to the API. The SDK stores the
// planned values of a failed update. The next read sets most fields from the
// API, but it keeps some from the state, such as min_nodes. Delete and a plan
// with -refresh=false also use the state, and delete sends the name. If apply
// fails before the cloud changes, apply must set such a field, and name, back
// to its old value. The update does this only for the fields of the steps
// that did not run.
type clusterUpdateStep struct {
	fields []string
	apply  func(ctx context.Context, d *schema.ResourceData, c *scylla.Client) diag.Diagnostics
}

// clusterUpdateSteps are the steps of an update, in the order in which the
// update applies them. A step that sends a cluster request waits for its end,
// because the API refuses a cluster request while another one is in progress.
var clusterUpdateSteps = []clusterUpdateStep{
	{fields: []string{"name"}, apply: updateName},
	{fields: []string{"min_nodes"}, apply: updateMinNodes},
	{fields: []string{"scaling"}, apply: updateScaling},
	{fields: []string{"client_encryption_mode"}, apply: updateEncryptionMode},
}

// keepOldValues keeps the old value of each changed field of steps that did
// not run. The SDK stores the planned values of a failed update. Without
// this, the next plan would not send a change of a field that the read keeps
// from the state, such as min_nodes.
func keepOldValues(d *schema.ResourceData, steps []clusterUpdateStep) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, step := range steps {
		for _, field := range step.fields {
			if old, _ := d.GetChange(field); d.HasChange(field) {
				diags = append(diags, diagerr.Internal(schemautils.Set(d, field, old))...)
			}
		}
	}
	return diags
}

// replicationFactorUnknownWarning warns that the plan did not compare the
// configured replication_factor with the cluster. State written before the
// attribute existed has no value until the next refresh, and
// planReplicationFactorChange clears the diff in that case.
func replicationFactorUnknownWarning(d *schema.ResourceData) diag.Diagnostics {
	if old, _ := d.GetChange("replication_factor"); old.(int) != 0 {
		return nil
	}
	config := d.GetRawConfig()
	if config.IsNull() || config.GetAttr("replication_factor").IsNull() {
		return nil
	}
	return diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("Replication factor of cluster %s was not checked", d.Id()),
		Detail: "The state has no replication_factor, so the plan did not compare the " +
			"configured value with the cluster. Run terraform refresh or a plan without " +
			"-refresh=false. If the value of the cluster is different, that plan replaces the cluster.",
	}}
}

// clusterDeletedDiag returns an error if err shows that the cluster is
// deleted or that its delete runs, and nil for other errors. The update
// keeps the cluster in the state: an update that removes it makes Terraform
// fail. The next refresh removes a DELETED cluster from the state.
func clusterDeletedDiag(clusterID int64, err error) diag.Diagnostics {
	if scylla.ClusterDeleteStateOf(nil, err) == scylla.ClusterNotDeleted {
		return nil
	}
	return diagerr.WithAction(nil, "Run terraform refresh. The refresh removes a deleted cluster from the state. "+
		"If the delete is in progress, wait until it ends.",
		"Cluster %d was deleted outside Terraform, or its delete is in progress", clusterID)
}

// updateName renames the cluster. The API refuses to rename a cluster that is
// not ACTIVE.
//
// When the API surely did not rename the cluster, for example because the name
// is already used, the state keeps the old name. When the API may have
// accepted the rename, for example after a general error, a 5xx answer or a
// failed wait for the request, the rename can still complete, so
// the state gets the new name, as for a resize. The next refresh reads the
// real name.
func updateName(ctx context.Context, d *schema.ResourceData, c *scylla.Client) diag.Diagnostics {
	oldName, newName := d.GetChange("name")
	keepName := func(diags diag.Diagnostics) diag.Diagnostics {
		return append(diags, diagerr.Internal(schemautils.Set(d, "name", oldName))...)
	}
	const renameFailed = "Cannot rename cluster %d to %q"

	clusterID, diags := diagerr.ParseID(d.Id(), "cluster")
	if diags != nil {
		return keepName(diags)
	}

	r, err := c.RenameCluster(ctx, clusterID, newName.(string))
	if err != nil {
		if diags := clusterDeletedDiag(clusterID, err); diags != nil {
			return keepName(diags)
		}
		failed := diagerr.Errorf(err, renameFailed, clusterID, newName)
		if scylla.MayHaveRun(err) && !scylla.IsRenameRefusedErr(err) {
			return failed
		}
		return keepName(failed)
	}

	end, err := c.WaitClusterRequestEnd(ctx, r.ID)
	if err != nil {
		return diagerr.Errorf(err, renameFailed, clusterID, newName)
	}
	if err := end.Err(); err != nil {
		return keepName(diagerr.Errorf(err, renameFailed, clusterID, newName))
	}
	return nil
}

func updateMinNodes(ctx context.Context, d *schema.ResourceData, scyllaClient *scylla.Client) diag.Diagnostics {
	// There are three scenarios:
	// - scale-out: newMinNodes > oldMinNodes
	// - scale-in: newMinNodes < oldMinNodes
	// - no-op: newMinNodes == oldMinNodes
	//
	// The update runs this step only when min_nodes changed.
	//
	// Scale-out is easy: we just request more nodes.
	//
	// Scale-in is more complicated. It may happen that it's currently
	// not possible, because after the scale-in there would be not enough
	// disk space. Such an update should fail, meaning that the value
	// of min_nodes should not be changed. A user can try again later.
	//
	// Note that it's not possible to update min_nodes and defer
	// scale-in until later, e.g., when there is enough disk space,
	// because min_nodes controls the resize API behavior rather
	// than controlling the desired state. If such a behavior is needed,
	// please consider X Cloud. More:
	// https://www.scylladb.com/product/scylladb-xcloud/

	oldMinNodesI, newMinNodesI := d.GetChange("min_nodes")
	oldMinNodes, newMinNodes := oldMinNodesI.(int), newMinNodesI.(int)

	// While the update checks whether to resize, a failure changes nothing in
	// the cloud, so keepMinNodes keeps min_nodes from the state. It does the
	// same for a resize request that ended and did not complete. The SDK
	// stores the planned values of a failed update, and the read keeps a
	// min_nodes below the node count, so a failed scale-in would never be
	// planned again. The planned values of fields outside the update steps
	// are stored as usual: for example, backup_retention_days changes only in
	// the state, and the delete reads it from there.
	keepMinNodes := func(diags diag.Diagnostics) diag.Diagnostics {
		return append(diags, diagerr.Internal(schemautils.Set(d, "min_nodes", oldMinNodes))...)
	}
	const resizeFailed = "Cannot resize cluster %d to %d nodes"

	clusterID, diags := diagerr.ParseID(d.Id(), "cluster")
	if diags != nil {
		return keepMinNodes(diags)
	}

	tflog.Debug(ctx, "Updating cluster min_nodes", map[string]interface{}{
		"cluster_id": clusterID,
		"old":        oldMinNodes,
		"new":        newMinNodes,
	})

	cluster, err := scyllaClient.GetCluster(ctx, clusterID)
	if err != nil {
		if diags := clusterDeletedDiag(clusterID, err); diags != nil {
			return keepMinNodes(diags)
		}
		return keepMinNodes(diagerr.Errorf(err, resizeFailed, clusterID, newMinNodes))
	}

	if n := len(cluster.Datacenters); n != 1 {
		return keepMinNodes(datacenterCountDiag(cluster.ID, n))
	}

	// Resize will fail if there is any ongoing cluster request.
	if err := scyllaClient.AwaitNoInProgressRequests(ctx, cluster.ID); err != nil {
		if diags := clusterDeletedDiag(clusterID, err); diags != nil {
			return keepMinNodes(diags)
		}
		return keepMinNodes(diagerr.Errorf(err, resizeFailed, clusterID, newMinNodes))
	}

	// Re-fetch the cluster to get the current node count after waiting,
	// as it may have changed during the wait period.
	cluster, err = scyllaClient.GetCluster(ctx, clusterID)
	if err != nil {
		if diags := clusterDeletedDiag(clusterID, err); diags != nil {
			return keepMinNodes(diags)
		}
		return keepMinNodes(diagerr.Errorf(err, resizeFailed, clusterID, newMinNodes))
	}

	// The read keeps min_nodes from the state while the datacenter has no
	// ACTIVE node, but the resize needs the instance, and the API reports
	// instance ID 0 then.
	if cluster.Datacenter.InstanceID == 0 {
		return keepMinNodes(noActiveNodeDiag(cluster.ID))
	}

	curNodesCount := len(model.NodesByStatus(cluster.Nodes, "ACTIVE"))

	if newMinNodes == curNodesCount {
		tflog.Debug(ctx, "Current number of nodes equals min_nodes; return", map[string]interface{}{
			"cluster_id":      clusterID,
			"cur_nodes_count": curNodesCount,
			"new_min_nodes":   newMinNodes,
		})
		return nil
	}

	// The API opens a support ticket for each resize that it sends to
	// support. While one waits for support, the update does not send it
	// again. A resize to another size goes through, because the user cannot
	// close the request that waits.
	pending, err := supportResize(ctx, scyllaClient, cluster.ID, cluster.Datacenter.ID, newMinNodes)
	if err != nil {
		return keepMinNodes(diagerr.Errorf(err, resizeFailed, clusterID, newMinNodes))
	}
	if pending != nil {
		return keepMinNodes(supportResizeDiag(cluster.ID, *pending, oldMinNodes))
	}

	tflog.Debug(ctx, "min_nodes is different than current number of nodes; proceed with resize", map[string]interface{}{
		"cluster_id":      clusterID,
		"cur_nodes_count": curNodesCount,
		"new_min_nodes":   newMinNodes,
	})

	// The API can save the resize request and still answer with an error.
	// So if the resize call or the wait fails, the update stores the planned
	// min_nodes, as before. Keeping the old value would plan the resize
	// again and could send it twice.
	resizeRequest, err := scyllaClient.ResizeCluster(
		ctx,
		cluster.ID,
		cluster.Datacenter.ID,
		cluster.Datacenter.InstanceID,
		newMinNodes,
	)
	if err != nil {
		return diagerr.Errorf(err, resizeFailed, clusterID, newMinNodes)
	}

	r, err := scyllaClient.WaitClusterRequestEnd(ctx, resizeRequest.ID)
	if err != nil {
		return diagerr.Errorf(err, resizeFailed, clusterID, newMinNodes)
	}

	if r.Completed() {
		return nil
	}
	return keepMinNodes(resizeEndedDiag(cluster.ID, r, oldMinNodes, newMinNodes))
}

// resizeEndedDiag is the error for a resize request r that ended and did not
// complete.
func resizeEndedDiag(clusterID int64, r model.ClusterRequest, oldMinNodes, newMinNodes int) diag.Diagnostics {
	if r.NotAutomated() {
		return supportResizeDiag(clusterID, r, oldMinNodes)
	}
	detail := fmt.Sprintf("The state keeps min_nodes = %d. Until the cluster has %d nodes, each apply sends the resize again.",
		oldMinNodes, newMinNodes)
	if r.ProgressDescription != "" {
		detail = "The API reports: " + r.ProgressDescription + "\n\n" + detail
	}
	return diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  fmt.Sprintf("Resize request %d of cluster %d ended with status %s", r.ID, clusterID, r.Status),
		Detail:   detail,
	}}
}

// supportResize returns the newest resize request of the cluster if the API
// sent it to support and it resizes datacenter dcID to nodes nodes, else nil.
func supportResize(ctx context.Context, c *scylla.Client, clusterID, dcID int64, nodes int) (*model.ClusterRequest, error) {
	reqs, err := c.ListClusterRequest(ctx, clusterID, scylla.ListClusterRequestParams{Type: "RESIZE_CLUSTER_V3"})
	if err != nil || len(reqs) == 0 {
		return nil, err
	}
	r := slices.MaxFunc(reqs, func(a, b model.ClusterRequest) int { return cmp.Compare(a.ID, b.ID) })
	if !r.NotAutomated() || r.TargetNodes(dcID) != nodes {
		return nil, nil
	}
	return &r, nil
}

// supportResizeDiag is the error for a resize request r that the API sent to
// support instead of doing it.
func supportResizeDiag(clusterID int64, r model.ClusterRequest, oldMinNodes int) diag.Diagnostics {
	detail := "The API did not resize the cluster (status NOT_AUTOMATED)."
	if reason := r.ManualProcessingReason(); reason != "" {
		detail += fmt.Sprintf(" Self-service does not allow this resize (%s).", reason)
	}
	detail += fmt.Sprintf(" Contact ScyllaDB Cloud support about request %d.\n\n"+
		"The state keeps min_nodes = %d. While request %d waits for support, the provider does not send this resize again. "+
		"To send it again, ask support to close or cancel request %d, then run apply.",
		r.ID, oldMinNodes, r.ID, r.ID)
	return diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  fmt.Sprintf("The API sent resize request %d of cluster %d to ScyllaDB Cloud support", r.ID, clusterID),
		Detail:   detail,
	}}
}

func updateScaling(ctx context.Context, d *schema.ResourceData, scyllaClient *scylla.Client) diag.Diagnostics {
	clusterID, diags := diagerr.ParseID(d.Id(), "cluster")
	if diags != nil {
		return diags
	}

	const failed = "Cannot change the scaling policy of cluster %d"

	cluster, err := scyllaClient.GetCluster(ctx, clusterID)
	if err != nil {
		if diags := clusterDeletedDiag(clusterID, err); diags != nil {
			return diags
		}
		return diagerr.Errorf(err, failed, clusterID)
	}

	if n := len(cluster.Datacenters); n != 1 {
		return datacenterCountDiag(cluster.ID, n)
	}

	instances, err := scyllaClient.ListCloudProviderInstancesPerRegion(ctx, cluster.CloudProviderID, cluster.Region.ID)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	cloudProvider := scyllaClient.Meta.ProviderByID(cluster.CloudProviderID)
	if cloudProvider == nil {
		return diagerr.WithAction(fmt.Errorf("the provider does not know cloud provider ID %d of the cluster", cluster.CloudProviderID),
			diagerr.Support, failed, clusterID)
	}

	desiredScaling, err := expandScaling(d.Get("scaling"), cluster.Region.ExternalID, instances, cloudProvider)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}
	if desiredScaling == nil {
		return diagerr.WithAction(nil, `Add the "scaling" block to the configuration, or replace the cluster.`,
			`Cannot remove the "scaling" block of cluster %d`, clusterID)
	}
	remoteScaling := cluster.Datacenters[0].Scaling

	if !hasScaling(cluster) {
		return diagerr.WithAction(errors.New("only an X Cloud cluster has a scaling policy"),
			`Remove the "scaling" block from the configuration, or replace the cluster.`, failed, clusterID)
	}

	if isScalingEqual(desiredScaling, remoteScaling) {
		return nil
	}

	request, err := scyllaClient.UpdateDcScalingPolicy(ctx, cluster.ID, cluster.Datacenter.ID, desiredScaling)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	if request == nil || request.ID == 0 {
		return diagerr.WithAction(errors.New("the API reply has no cluster request ID"), diagerr.Support, failed, clusterID)
	}

	if err := scyllaClient.AwaitClusterRequest(ctx, request.ID); err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	return nil
}
