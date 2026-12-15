package cluster

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// createErrorDiags returns the error of a failed cluster create. When the API
// may have made the cluster, it looks for a cluster with the same name and
// tells the user how to import it.
func createErrorDiags(ctx context.Context, c *scylla.Client, name string, err error) diag.Diagnostics {
	const summary = "Cannot create cluster %q"
	if !scylla.MayHaveRun(err) {
		return diagerr.Errorf(err, summary, name)
	}

	action := fmt.Sprintf("The API may have created cluster %q. Look for it in ScyllaDB Cloud before you apply again.", name)

	clusters, _, lerr := c.ListClusters(ctx)
	if lerr != nil {
		tflog.Warn(ctx, "failed to list clusters after a create error", map[string]interface{}{"error": lerr.Error()})
		return diagerr.WithAction(err, action, summary, name)
	}
	for _, cl := range clusters {
		if cl.ClusterName == name && !strings.EqualFold(cl.Status, "DELETED") {
			action = fmt.Sprintf("The API may have created cluster %q: a cluster with this name has ID %d. "+
				"If Terraform created it, import it with \"terraform import <resource address> %d\". "+
				"If not, delete it or change the name in the configuration.", name, cl.ID, cl.ID)
			break
		}
	}
	return diagerr.WithAction(err, action, summary, name)
}

func resourceClusterCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		scyllaClient         = meta.(*scylla.Client)
		clusterCreateRequest = &model.ClusterCreateRequest{
			ClusterName:          d.Get("name").(string),
			BroadcastType:        "PRIVATE",
			ReplicationFactor:    defaultReplicationFactor,
			UserAPIInterface:     d.Get("user_api_interface").(string),
			EnableDNSAssociation: d.Get("enable_dns").(bool),
			Placement:            "true",
		}
		cidr, cidrOK     = d.GetOk("cidr_block")
		byoa, byoaOK     = d.GetOk("byoa_id")
		enableVpcPeering = d.Get("enable_vpc_peering").(bool)
	)

	if !enableVpcPeering {
		clusterCreateRequest.BroadcastType = "PUBLIC"
	}

	if rf, ok := d.GetOk("replication_factor"); ok {
		clusterCreateRequest.ReplicationFactor = int64(rf.(int))
	}

	if clusterCreateRequest.UserAPIInterface == "ALTERNATOR" {
		clusterCreateRequest.AlternatorWriteIsolation = d.Get("alternator_write_isolation").(string)
	}

	if byoaOK {
		clusterCreateRequest.AccountCredentialID = int64(byoa.(int))
	}

	if !cidrOK {
		cidr = "172.31.0.0/16"
		if err := schemautils.Set(d, "cidr_block", cidr); err != nil {
			return diagerr.Internal(err)
		}
	}

	clusterCreateRequest.CidrBlock = cidr.(string)

	cd, err := resolveCloudData(ctx, scyllaClient, d)
	if err != nil {
		return diagerr.Errorf(err, "Cannot create cluster %q", clusterCreateRequest.ClusterName)
	}
	cloudProvider, instances := cd.provider, cd.instances
	clusterCreateRequest.CloudProviderID = cloudProvider.CloudProvider.ID
	clusterCreateRequest.RegionID = cd.region.ID
	clusterCreateRequest.Scaling = cd.scaling
	if cd.instance != nil {
		clusterCreateRequest.InstanceID = cd.instance.ID
		clusterCreateRequest.NumberOfNodes = int64(d.Get("min_nodes").(int))
	}
	clusterCreateRequest.AvailabilityZoneIDs = cd.zones
	clusterCreateRequest.ScyllaVersionID = cd.versionID

	clusterCreateRequest.EncryptionAtRest, err = expandEncryptionAtRest(d.Get("cloud").(string), d.Get("encryption_at_rest"))
	if err != nil {
		return diagerr.Errorf(err, "Cannot create cluster %q", clusterCreateRequest.ClusterName)
	}

	cr, err := scyllaClient.CreateCluster(ctx, clusterCreateRequest)
	if err != nil {
		return createErrorDiags(ctx, scyllaClient, clusterCreateRequest.ClusterName, err)
	}

	// Save the ID before the wait. If a later step fails, Terraform keeps the
	// cluster in state as tainted, and the next apply replaces it.
	d.SetId(strconv.FormatInt(cr.ClusterID, 10))

	if err := schemautils.Set(d, "request_id", cr.ID); err != nil {
		return diagerr.Internal(err)
	}

	if err := scyllaClient.AwaitClusterRequest(ctx, cr.ID); err != nil {
		return diagerr.Errorf(err, "Cannot complete the create of cluster %d", cr.ClusterID)
	}

	warns := createEncryptionMode(ctx, d, scyllaClient, cr.ClusterID)

	cluster, err := scyllaClient.GetCluster(ctx, cr.ClusterID)
	if err != nil {
		return append(warns, diagerr.Errorf(err, "Cannot read cluster %d", cr.ClusterID)...)
	}

	if n := len(cluster.Datacenters); n != 1 {
		return append(warns, datacenterCountDiag(cluster.ID, n)...)
	}

	instance, err := standardInstance(cluster, instances, cloudProvider)
	if err != nil {
		return append(warns, diagerr.WithAction(err, diagerr.Support, "Cannot read cluster %d", cluster.ID)...)
	}
	caCert, certWarns := fetchCACertificate(ctx, scyllaClient, cluster.ID, "")
	warns = append(warns, certWarns...)

	err = setClusterKVs(d, cluster, cloudProvider.CloudProvider.Name, instance, caCert, instances, cloudProvider)
	if err != nil {
		return append(warns, diagerr.Internal(err)...)
	}

	return warns
}

// failedCreateStatus is the status Read stores for a cluster whose create
// request failed.
const failedCreateStatus = "CREATE_FAILED"

// failedCreateDiags keeps a cluster whose create request failed in state
// without an error, so that plan and destroy still work.
func failedCreateDiags(ctx context.Context, c *scylla.Client, d *schema.ResourceData, r model.ClusterRequest) diag.Diagnostics {
	if err := schemautils.Set(d, "status", failedCreateStatus); err != nil {
		return diagerr.Internal(err)
	}
	diags := diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("The create request of cluster %d failed", r.ClusterID),
		Detail: fmt.Sprintf("Cluster request ID %d failed (%s at %d%%): %s\n\n"+
			"Destroy or replace this cluster.",
			r.ID, r.RequestType, r.ProgressPercent, r.ProgressDescription),
	}}
	// Delete needs the name. An imported cluster has no name in state yet.
	// Without it, a later destroy fails, so the refresh fails now.
	if d.Get("name").(string) == "" {
		if err := setFailedClusterName(ctx, c, d, r.ClusterID); err != nil {
			return append(diags, diagerr.Errorf(err, "Cannot read the name of cluster %d", r.ClusterID)...)
		}
	}
	return diags
}

// setFailedClusterName sets the name of a cluster whose create failed, from
// the cluster list. The cluster may have no datacenter, so GetCluster cannot
// read it.
func setFailedClusterName(ctx context.Context, c *scylla.Client, d *schema.ResourceData, clusterID int64) error {
	clusters, unreadable, err := c.ListClusters(ctx)
	if err != nil {
		return err
	}
	for _, cl := range clusters {
		if cl.ID == clusterID {
			return schemautils.Set(d, "name", cl.ClusterName)
		}
	}
	tflog.Warn(ctx, "failed cluster not found in the cluster list", map[string]interface{}{
		"cluster_id":          clusterID,
		"unreadable_clusters": unreadable,
	})
	return nil
}
