package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// stopIfDeleted reports whether read must stop because the cluster is
// deleted. A DELETED cluster leaves the state, and the next plan creates it
// again. For CLUSTER_DELETED the cluster can be PENDING_DELETE, so it stays
// in the state until it is DELETED, and a destroy waits for the delete. cl
// is nil for a call that does not read the cluster.
func stopIfDeleted(d *schema.ResourceData, cl *model.Cluster, err error) bool {
	switch scylla.ClusterDeleteStateOf(cl, err) {
	case scylla.ClusterDeleted:
		d.SetId("")
		return true
	case scylla.ClusterDeleting:
		return true
	}
	return false
}

func resourceClusterRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	scyllaClient := meta.(*scylla.Client)

	clusterID, diags := diagerr.ParseID(d.Id(), "cluster")
	if diags != nil {
		return diags
	}

	reqs, err := scyllaClient.ListClusterRequest(
		ctx,
		clusterID,
		scylla.ListClusterRequestParams{Type: "CREATE_CLUSTER"},
	)
	switch {
	case stopIfDeleted(d, nil, err):
		return nil
	case err != nil:
		return diagerr.Errorf(err, "Cannot read the create request of cluster %d", clusterID)
	case len(reqs) != 1:
		return diagerr.WithAction(fmt.Errorf("the API sent %d create requests, but a cluster has 1", len(reqs)),
			diagerr.Support, "Cannot read the create request of cluster %d", clusterID)
	}
	if err := schemautils.Set(d, "request_id", reqs[0].ID); err != nil {
		return diagerr.Internal(err)
	}

	if !reqs[0].Completed() {
		r, err := scyllaClient.WaitClusterRequestEnd(ctx, reqs[0].ID)
		switch {
		case stopIfDeleted(d, nil, err):
			return nil
		case err != nil:
			return diagerr.Errorf(err, "Cannot complete the create of cluster %d", clusterID)
		}
		if r.Failed() {
			return failedCreateDiags(ctx, scyllaClient, d, r)
		}
		if err := r.Err(); err != nil {
			return diagerr.Errorf(err, "Cannot complete the create of cluster %d", clusterID)
		}
	}

	cluster, err := scyllaClient.GetCluster(ctx, clusterID)
	switch {
	case stopIfDeleted(d, cluster, err):
		return nil
	case err != nil:
		return diagerr.Errorf(err, "Cannot read cluster %d", clusterID)
	}

	p := scyllaClient.Meta.ProviderByID(cluster.CloudProviderID)
	if p == nil {
		return diagerr.WithAction(fmt.Errorf("the provider does not know cloud provider ID %d of the cluster", cluster.CloudProviderID),
			diagerr.Support, "Cannot read cluster %d", cluster.ID)
	}

	if n := len(cluster.Datacenters); n != 1 {
		return datacenterCountDiag(cluster.ID, n)
	}

	instances, err := scyllaClient.ListCloudProviderInstancesPerRegion(ctx, cluster.CloudProviderID, cluster.Region.ID)
	if err != nil {
		return diagerr.Errorf(err, "Cannot read the node types of region %s for cluster %d", cluster.Region.ExternalID, cluster.ID)
	}

	instance, err := standardInstance(cluster, instances, p)
	if err != nil {
		return diagerr.WithAction(err, diagerr.Support, "Cannot read cluster %d", cluster.ID)
	}

	// Without the instance, the read keeps node_type from the state, and the
	// state of an import has none.
	if instance == nil && !hasScaling(cluster) && d.Get("node_type").(string) == "" {
		return noActiveNodeDiag(cluster.ID)
	}

	caCert, warns := fetchCACertificate(ctx, scyllaClient, clusterID, d.Get("ca_certificate").(string))
	err = setClusterKVs(d, cluster, p.CloudProvider.Name, instance, caCert, instances, p)
	if err != nil {
		return diagerr.Internal(err)
	}

	// The plan shows no change for the values kept from the state, so say
	// that they were not checked.
	if instance == nil && !hasScaling(cluster) {
		warns = append(warns, diag.Diagnostic{
			Severity: diag.Warning,
			Summary:  fmt.Sprintf("cluster %d has no ACTIVE node", cluster.ID),
			Detail:   "The read keeps node_type, node_disk_size and min_nodes from the state, and does not check them for changes made outside Terraform.",
		})
	}

	return append(warns, alternatorIsolationWarning(cluster)...)
}

// alternatorIsolationWarning warns about an Alternator cluster for which the
// API has no write isolation. Such clusters were made on Scylla before 4.1,
// when the value was optional. The real value is only in scylla.yaml on the
// nodes, so the state keeps "" and the plan can replace the cluster.
func alternatorIsolationWarning(cluster *model.Cluster) diag.Diagnostics {
	if cluster.UserAPIInterface != "ALTERNATOR" || cluster.AlternatorWriteIsolation != "" {
		return nil
	}
	return diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("Write isolation of cluster %d is unknown", cluster.ID),
		Detail: "The API has no Alternator write isolation for this cluster. " +
			"The plan replaces the cluster if alternator_write_isolation in the configuration " +
			"is different from the empty value in the state. " +
			"To keep the cluster, add alternator_write_isolation to lifecycle.ignore_changes.",
	}}
}

// noActiveNodeDiag is the error for a cluster whose datacenter has no ACTIVE
// node. The API then reports instance ID 0, so the instance is unknown.
func noActiveNodeDiag(clusterID int64) diag.Diagnostics {
	return diagerr.WithAction(errors.New("the cluster has no ACTIVE node, so its node_type is unknown"),
		"Try again when the cluster has ACTIVE nodes.", "Cannot read the node type of cluster %d", clusterID)
}

// datacenterCountDiag is the error for a cluster that does not have exactly
// 1 datacenter.
func datacenterCountDiag(clusterID int64, n int) diag.Diagnostics {
	return diagerr.WithAction(errors.New("the provider supports only clusters that have 1 datacenter"),
		"If you added a datacenter outside of Terraform, remove the cluster from the Terraform state. "+
			"If not, contact ScyllaDB Cloud support.",
		"Cluster %d has %d datacenters", clusterID, n)
}

// fetchCACertificate retrieves the cluster's CA certificate. Clusters without
// in-transit encryption (error 041201) yield an empty string. Any other
// failure is downgraded to a warning and prev is returned, so a misbehaving
// certificate endpoint never breaks plan/refresh or leaks a created cluster.
func fetchCACertificate(ctx context.Context, c *scylla.Client, clusterID int64, prev string) (string, diag.Diagnostics) {
	cert, err := c.GetClusterCertificate(ctx, clusterID)
	switch {
	case scylla.IsEncryptionDisabledErr(err):
		return "", nil
	case err != nil:
		return prev, diag.Diagnostics{{
			Severity: diag.Warning,
			Summary:  fmt.Sprintf("Unable to retrieve CA certificate for cluster %d", clusterID),
			Detail:   err.Error(),
		}}
	}
	return cert.Content, nil
}

// standardInstance returns the instance a Standard cluster runs on, from the
// instances of its region. It returns nil for an X Cloud cluster, which picks
// its instances from the scaling policy and changes them as it scales. It
// also returns nil while the datacenter has no ACTIVE node: the API then
// reports instance ID 0.
func standardInstance(cluster *model.Cluster, instances []model.CloudProviderInstance, p *scylla.CloudProvider) (*model.CloudProviderInstance, error) {
	if hasScaling(cluster) || cluster.Datacenter.InstanceID == 0 {
		return nil, nil
	}

	i := p.InstanceByIDFromInstances(cluster.Datacenter.InstanceID, instances)
	if i == nil {
		return nil, fmt.Errorf("the provider does not know instance ID %d of the cluster", cluster.Datacenter.InstanceID)
	}
	return i, nil
}

// setClusterKVs sets the state from cluster. instance is the instance of a
// Standard cluster, from standardInstance.
func setClusterKVs(d *schema.ResourceData, cluster *model.Cluster, providerName string, instance *model.CloudProviderInstance, caCert string, instances []model.CloudProviderInstance, cloudProvider *scylla.CloudProvider) error {
	s := schemautils.NewSetter(d)
	s.Set("cluster_id", cluster.ID)
	s.Set("name", cluster.ClusterName)
	s.Set("cloud", providerName)
	s.Set("region", cluster.Region.ExternalID)

	nodeCount := len(model.NodesByStatus(cluster.Nodes, "ACTIVE"))
	s.Set("node_count", nodeCount)

	if hasScaling(cluster) {
		// min_nodes, node_type and node_disk_size describe a Standard cluster.
		// For X Cloud the scaling policy owns them and the control plane keeps
		// changing the instance as the cluster scales, so tracking them would
		// report drift after every scaling event. The SDK cannot store null in
		// a primitive, so they read back as 0 and "".
		s.Set("min_nodes", nil)
		s.Set("node_type", nil)
		s.Set("node_disk_size", nil)
		scaling, err := flattenScaling(cluster.Datacenters[0].Scaling, instances, cloudProvider)
		if err != nil {
			return err
		}
		s.Set("scaling", scaling)
	} else if instance == nil {
		// Without the instance, which the API cannot report while the
		// datacenter has no ACTIVE node, keep min_nodes, node_type and
		// node_disk_size: 0 and "" would plan a resize or a replacement.
		s.Set("scaling", []map[string]interface{}{})
	} else if minNodes, ok := d.GetOk("min_nodes"); !ok {
		s.Set("scaling", []map[string]interface{}{})
		s.Set("min_nodes", nodeCount)
	} else if minNodes.(int) > nodeCount {
		s.Set("scaling", []map[string]interface{}{})
		// If the cluster was scaled in outside of the Terraform,
		// set min_nodes to its new value. It should result in
		// scale out as it will diverge from what's in the .tf
		// file, which is a true desired state.
		//
		// This covers the following scenario:
		//  - create a cluster using TF with min_nodes = 6,
		//  - scale-in using API
		//  - run "tf apply"
		// Expectations: min_nodes should be updated and the apply should result in scale-out.
		s.Set("min_nodes", nodeCount)
	} else {
		s.Set("scaling", []map[string]interface{}{})
	}

	s.Set("user_api_interface", cluster.UserAPIInterface)

	// 0 means the API did not report a value. The state keeps what it has
	// instead of a guessed default.
	if cluster.ReplicationFactor > 0 {
		s.Set("replication_factor", cluster.ReplicationFactor)
	}

	if !hasScaling(cluster) && instance != nil {
		s.Set("node_type", instance.ExternalID)
	}
	s.Set("node_dns_names", model.NodesDNSNames(cluster.Nodes))
	s.Set("node_private_ips", model.NodesPrivateIPs(cluster.Nodes))
	s.Set("cidr_block", cluster.Datacenter.CIDRBlock)
	s.Set("scylla_version", cluster.ScyllaVersion.Version)
	s.Set("enable_vpc_peering", !strings.EqualFold(cluster.BroadcastType, "PUBLIC"))
	s.Set("enable_dns", cluster.DNS)
	s.Set("datacenter", cluster.Datacenter.Name)
	s.Set("status", cluster.Status)
	s.Set("ca_certificate", caCert)
	s.Set("client_encryption_mode", encryptionModeFromAPI(cluster.EncryptionMode))
	s.Set("encryption_at_rest", flattenEncryptionAtRest(cluster.EncryptionAtRest))

	if cluster.UserAPIInterface == "ALTERNATOR" {
		s.Set("alternator_write_isolation", cluster.AlternatorWriteIsolation)
	}

	if id := cluster.Datacenter.AccountCloudProviderCredentialID; id >= 1000 {
		s.Set("byoa_id", id)
	}

	if !hasScaling(cluster) && instance != nil {
		s.Set("node_disk_size", instance.TotalStorage)
	}

	azIDs := cluster.Datacenter.AvailabilityZoneIDs()
	if azIDs == nil {
		// Prevent stale data in case the new value is empty or missing.
		azIDs = []string{}
	}
	s.Set("availability_zone_ids", azIDs)

	return s.Err()
}
