package cluster

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// createClusterWithEncryptionFallback creates the cluster, retrying once
// without encryption at rest when the account is not entitled to it and the
// user never asked for it.
//
// Encryption at rest is on by default, so an account without the entitlement
// would otherwise fail every "terraform apply" over a setting it did not
// choose. The retry is deliberately narrow: only error 040723, which the API
// rejects on the cluster POST before anything is provisioned. Retrying on any
// other error risks creating a second cluster, because CreateCluster also
// fetches the cluster request it just enqueued.
//
// An explicitly configured block always fails hard - a user who asked for
// encryption must not silently get an unencrypted cluster.
func createClusterWithEncryptionFallback(
	ctx context.Context,
	c *scylla.Client,
	req *model.ClusterCreateRequest,
	encryptionConfigured bool,
) (*model.ClusterRequest, diag.Diagnostics, error) {
	cr, err := c.CreateCluster(ctx, req)
	if err == nil {
		return cr, nil, nil
	}

	if encryptionConfigured || req.EncryptionAtRest == nil || !scylla.IsEncryptionAtRestUnavailableErr(err) {
		return nil, nil, err
	}

	tflog.Debug(ctx, "Account is not entitled to encryption at rest; retrying without it", map[string]interface{}{
		"cluster_name": req.ClusterName,
	})

	req.EncryptionAtRest = nil

	cr, err = c.CreateCluster(ctx, req)
	if err != nil {
		return nil, nil, err
	}

	return cr, diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("Cluster %q was created without encryption at rest", req.ClusterName),
		Detail: "This account is not entitled to encryption at rest, which new clusters use by " +
			"default. The cluster was created unencrypted. Contact ScyllaDB Cloud support to " +
			`enable it, or set "enabled = false" in the "encryption_at_rest" block to silence ` +
			"this warning.",
	}}, nil
}

// createErrorDiags returns the error of a failed cluster create. When the API
// may have made the cluster, it looks for a cluster with the same name and
// tells the user how to import it.
func createErrorDiags(ctx context.Context, c *scylla.Client, name string, err error) diag.Diagnostics {
	d := diag.Diagnostic{
		Severity: diag.Error,
		Summary:  fmt.Sprintf("failed to create a cluster request: %s", err),
	}
	if !scylla.MayHaveRun(err) {
		return diag.Diagnostics{d}
	}

	d.Detail = fmt.Sprintf("The API may have created cluster %q. Look for it in ScyllaDB Cloud before you apply again.", name)

	clusters, _, lerr := c.ListClusters(ctx)
	if lerr != nil {
		tflog.Warn(ctx, "failed to list clusters after a create error", map[string]interface{}{"error": lerr.Error()})
		return diag.Diagnostics{d}
	}
	for _, cl := range clusters {
		if cl.ClusterName == name && !strings.EqualFold(cl.Status, "DELETED") {
			d.Detail = fmt.Sprintf("The API may have created cluster %q: a cluster with this name has ID %d. "+
				"If Terraform created it, import it with \"terraform import <resource address> %d\". "+
				"Otherwise, delete it or change the name in the configuration.", name, cl.ID, cl.ID)
			break
		}
	}
	return diag.Diagnostics{d}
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
			return diag.FromErr(err)
		}
	}

	clusterCreateRequest.CidrBlock = cidr.(string)

	cd, err := resolveCloudData(ctx, scyllaClient, d)
	if err != nil {
		return diag.FromErr(err)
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
		return diag.FromErr(err)
	}

	_, encryptionConfigured := configuredEncryptionAtRest(d.GetRawConfig())

	cr, warns, err := createClusterWithEncryptionFallback(ctx, scyllaClient, clusterCreateRequest, encryptionConfigured)
	if err != nil {
		return createErrorDiags(ctx, scyllaClient, clusterCreateRequest.ClusterName, err)
	}

	// Save the ID before the wait. If a later step fails, Terraform keeps the
	// cluster in state as tainted, and the next apply replaces it.
	d.SetId(strconv.FormatInt(cr.ClusterID, 10))

	// fail keeps the warnings so far, such as the encryption fallback.
	fail := func(format string, a ...any) diag.Diagnostics {
		return append(warns, diag.Errorf(format, a...)...)
	}

	if err := schemautils.Set(d, "request_id", cr.ID); err != nil {
		return fail("%s", err)
	}

	if err := scyllaClient.AwaitClusterRequest(ctx, cr.ID); err != nil {
		return fail("failed to wait for request %d creating cluster %d: %s", cr.ID, cr.ClusterID, err)
	}

	cluster, err := scyllaClient.GetCluster(ctx, cr.ClusterID)
	if err != nil {
		return fail("failed to read cluster %d: %s", cr.ClusterID, err)
	}

	if n := len(cluster.Datacenters); n != 1 {
		return fail("clusters without datacenter or multi-datacenter clusters are not currently supported (found %d datacenters)", n)
	}

	instance, err := standardInstance(cluster, instances, cloudProvider)
	if err != nil {
		return fail("%s", err)
	}
	caCert, certWarns := fetchCACertificate(ctx, scyllaClient, cluster.ID, "")
	warns = append(warns, certWarns...)

	err = setClusterKVs(d, cluster, cloudProvider.CloudProvider.Name, instance, caCert, instances, cloudProvider)
	if err != nil {
		return fail("failed to set cluster values for cluster %d: %s", cluster.ID, err)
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
		return diag.FromErr(err)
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
			return append(diags, diag.Errorf("failed to read the name of cluster %d: %s", r.ClusterID, err)...)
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
