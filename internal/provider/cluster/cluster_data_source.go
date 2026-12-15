package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func DataSourceCluster() *schema.Resource {
	return &schema.Resource{
		Description: "Reads a cluster of the account by its ID or by its name. " +
			"Use it to get the datacenters and the nodes of a cluster that this configuration does not manage. " +
			"The cluster can have more than one datacenter.",

		ReadContext: dataSourceClusterRead,

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "The ID of the cluster. Set exactly one of `cluster_id` and `name`.",
				Type:        schema.TypeInt,
				Optional:    true,
				Computed:    true,
				ExactlyOneOf: []string{
					"cluster_id",
					"name",
				},
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
			},
			"name": {
				Description: "The name of the cluster. Set exactly one of `cluster_id` and `name`. " +
					"The read fails when no cluster or more than one cluster has this name.",
				Type:             schema.TypeString,
				Optional:         true,
				Computed:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringIsNotEmpty),
			},
			"status": {
				Description: "The status of the cluster, for example `ACTIVE`.",
				Type:        schema.TypeString,
				Computed:    true,
			},
			"cloud": {
				Description: "The cloud provider of the cluster: `AWS` or `GCP`.",
				Type:        schema.TypeString,
				Computed:    true,
			},
			"scylla_version": {
				Description: "The ScyllaDB version of the cluster.",
				Type:        schema.TypeString,
				Computed:    true,
			},
			"user_api_interface": {
				Description: "The API of the cluster: `CQL` or `ALTERNATOR`.",
				Type:        schema.TypeString,
				Computed:    true,
			},
			"enable_dns": {
				Description: "Whether the nodes have DNS names.",
				Type:        schema.TypeBool,
				Computed:    true,
			},
			"enable_vpc_peering": {
				Description: "Whether the cluster uses private IP addresses only. " +
					"If true, clients connect to the cluster only through a private connection.",
				Type:     schema.TypeBool,
				Computed: true,
			},
			"client_encryption_mode": {
				Description: "The client-to-node encryption mode: " +
					"`required` (TLS only), `optional` (TLS and plaintext) or `disabled` (plaintext only).",
				Type:     schema.TypeString,
				Computed: true,
			},
			"ca_certificate": {
				Description: "The PEM-encoded CA certificate used to verify TLS (client-to-node encrypted) " +
					"connections to the cluster. Empty if in-transit encryption is not enabled, " +
					"or if the cluster is not `ACTIVE`.",
				Type:     schema.TypeString,
				Computed: true,
			},
			"encryption_at_rest": {
				Description: "The database-level encryption at rest, as a list with one item. " +
					"`enabled` is true when the cluster data is encrypted at rest. " +
					"`provider` is the key provider: `scylla-aws` or `scylla-gcp` for a ScyllaDB-managed key, " +
					"`aws` or `gcp` for a customer-managed key. " +
					"`key_id` is the ID of the key in ScyllaDB Cloud. " +
					"`provider` and `key_id` are empty when `enabled` is false.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"enabled":  {Type: schema.TypeBool, Computed: true},
					"provider": {Type: schema.TypeString, Computed: true},
					"key_id":   {Type: schema.TypeString, Computed: true},
				}},
			},
			"alternator_write_isolation": {
				Description: "The write isolation policy of an `ALTERNATOR` cluster: " +
					"`forbid`, `only_rmw_uses_lwt` or `always`. " +
					"Empty for a `CQL` cluster, and when the API does not report it.",
				Type:     schema.TypeString,
				Computed: true,
			},
			"datacenters": {
				Description: "The `ACTIVE` datacenters of the cluster, in the order in which they were added. " +
					"A datacenter that is being added or deleted is not in the list. " +
					"`name` is the name of the datacenter (e.g. `AWS_US_EAST_1`), " +
					"the value for the `datacenter` argument of resources such as `scylladbcloud_vpc_peering`. " +
					"`region` is the cloud region (e.g. `us-east-1`). " +
					"`cidr_block` is the CIDR block of the datacenter network. " +
					"`replication_factor` is the replication factor of the datacenter, and also its number of racks. " +
					"`byoa_id` is the ID of your cloud account (BYOA) that the datacenter runs in, " +
					"0 when it runs in an account of ScyllaDB.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"name":               {Type: schema.TypeString, Computed: true},
					"region":             {Type: schema.TypeString, Computed: true},
					"cidr_block":         {Type: schema.TypeString, Computed: true},
					"replication_factor": {Type: schema.TypeInt, Computed: true},
					"byoa_id":            {Type: schema.TypeInt, Computed: true},
				}},
			},
			"nodes": {
				Description: "The `ACTIVE` database nodes of the datacenters in `datacenters`, " +
					"in the order of their datacenters, then in the order in which they were added. " +
					"Vector search nodes are not in the list. " +
					"`datacenter` is the name of the datacenter of the node. " +
					"`node_type` is the instance type (e.g. `i8g.large`), empty when the API does not report it. " +
					"`node_disk_size` is the disk size in gigabytes, 0 when the API does not report it. " +
					"`availability_zone_id` is the ID of the availability zone (e.g. `use1-az1`). " +
					"`dns_name` is the DNS name. ScyllaDB Cloud gives a DNS name only to some nodes, so it can be empty. " +
					"`private_ip` is the private IP address. " +
					"`public_ip` is the public IP address, empty when `enable_vpc_peering` is true.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"datacenter":           {Type: schema.TypeString, Computed: true},
					"node_type":            {Type: schema.TypeString, Computed: true},
					"node_disk_size":       {Type: schema.TypeInt, Computed: true},
					"availability_zone_id": {Type: schema.TypeString, Computed: true},
					"dns_name":             {Type: schema.TypeString, Computed: true},
					"private_ip":           {Type: schema.TypeString, Computed: true},
					"public_ip":            {Type: schema.TypeString, Computed: true},
				}},
			},
		},
	}
}

func dataSourceClusterRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)

	var diags diag.Diagnostics
	id := int64(d.Get("cluster_id").(int))
	if id == 0 {
		if id, diags = clusterIDByName(ctx, c, d.Get("name").(string)); diags.HasError() {
			return diags
		}
	}

	cluster, err := c.GetClusterDetails(ctx, id)
	switch {
	case scylla.ClusterDeleteStateOf(cluster, err) != scylla.ClusterNotDeleted:
		return diagerr.WithAction(errors.New("the cluster is deleted"),
			"Use the ID or the name of a cluster that exists.", "Cannot read cluster %d", id)
	case scylla.IsForbiddenErr(err):
		return diagerr.WithAction(fmt.Errorf("%w: the account of the API token has no cluster with this ID", err),
			"Correct cluster_id.", "Cannot read cluster %d", id)
	case err != nil:
		return diagerr.Errorf(err, "Cannot read cluster %d", id)
	}

	p := c.Meta.ProviderByID(cluster.CloudProviderID)
	if p == nil {
		return diagerr.WithAction(fmt.Errorf("the provider does not know cloud provider ID %d of the cluster", cluster.CloudProviderID),
			diagerr.Support, "Cannot read cluster %d", id)
	}

	datacenters, err := flattenDatacenters(cluster.Datacenters)
	if err != nil {
		return diagerr.WithAction(err, diagerr.Support, "Cannot read cluster %d", id)
	}

	// A cluster gets its encryption mode before its certificate. So during the
	// create and after a failed create, the certificate GET can return an error.
	// For a short time, this is also true for an ACTIVE cluster that gets
	// encryption for the first time. The read then fails, because an empty value
	// could replace a good certificate in the configuration of a client.
	var caCert string
	if cluster.Status == "ACTIVE" {
		cert, err := c.GetClusterCertificate(ctx, id)
		switch {
		case scylla.IsEncryptionDisabledErr(err):
		case err != nil:
			return diagerr.Errorf(err, "Cannot read the CA certificate of cluster %d", id)
		default:
			caCert = cert.Content
		}
	}

	var version string
	if cluster.ScyllaVersion != nil {
		version = cluster.ScyllaVersion.Version
	}

	var writeIsolation string
	if cluster.UserAPIInterface == "ALTERNATOR" {
		writeIsolation = cluster.AlternatorWriteIsolation
	}

	d.SetId(strconv.FormatInt(cluster.ID, 10))
	s := schemautils.NewSetter(d)
	s.Set("cluster_id", cluster.ID)
	s.Set("name", cluster.ClusterName)
	s.Set("status", cluster.Status)
	s.Set("cloud", p.CloudProvider.Name)
	s.Set("scylla_version", version)
	s.Set("user_api_interface", cluster.UserAPIInterface)
	s.Set("enable_dns", cluster.DNS)
	s.Set("enable_vpc_peering", !strings.EqualFold(cluster.BroadcastType, "PUBLIC"))
	s.Set("client_encryption_mode", encryptionModeFromAPI(cluster.EncryptionMode))
	s.Set("ca_certificate", caCert)
	s.Set("encryption_at_rest", flattenEncryptionAtRest(cluster.EncryptionAtRest))
	s.Set("alternator_write_isolation", writeIsolation)
	s.Set("datacenters", datacenters)
	s.Set("nodes", flattenNodes(cluster.Nodes, cluster.Datacenters))
	return append(diags, diagerr.Internal(s.Err())...)
}

// clusterIDByName returns the ID of the one cluster that has the name name.
// The API refuses a name that another cluster has, unless the create of that
// cluster failed (BOOTSTRAP_ERROR). So a match with a different status is
// almost certainly the correct cluster, also when the API could not read some
// clusters. Only two creates or renames at the same time can break this, so
// the result then has a warning.
func clusterIDByName(ctx context.Context, c *scylla.Client, name string) (int64, diag.Diagnostics) {
	const failed = "Cannot find the cluster with the name %q"

	clusters, unreadable, err := c.ListClusters(ctx)
	if err != nil {
		return 0, diagerr.Errorf(err, failed, name)
	}

	var (
		ids    []int64
		status string
	)
	for _, cl := range clusters {
		if cl.ClusterName == name {
			ids = append(ids, cl.ID)
			status = cl.Status
		}
	}

	switch {
	case len(ids) > 1:
		return 0, diagerr.WithAction(fmt.Errorf("clusters %v have this name", ids),
			"Set cluster_id instead of name to select one of them.", failed, name)
	case len(ids) == 1 && unreadable == 0:
		return ids[0], nil
	case len(ids) == 1 && status == "BOOTSTRAP_ERROR":
		return 0, diagerr.WithAction(fmt.Errorf("cluster %d has this name, but its create failed, and the API could not read %d of the clusters of the account, which can have the same name", ids[0], unreadable),
			"Try again later, or set cluster_id instead of name.", failed, name)
	case len(ids) == 1:
		return ids[0], diag.Diagnostics{{
			Severity: diag.Warning,
			Summary:  fmt.Sprintf("The API could not read %d of the clusters of the account", unreadable),
			Detail: fmt.Sprintf("Cluster %d is the only readable cluster with the name %q. "+
				"If it is not the correct cluster, set cluster_id instead of name.", ids[0], name),
		}}
	case unreadable > 0:
		return 0, diagerr.WithAction(fmt.Errorf("no cluster in the list has this name, but the API could not read %d of the clusters of the account", unreadable),
			diagerr.Retry, failed, name)
	}
	return 0, diagerr.WithAction(errors.New("no cluster of the account has this name"),
		"Correct the name. Names are case-sensitive.", failed, name)
}

// flattenDatacenters returns the datacenters sorted by ID. The API sends them
// in no fixed order, and IDs grow, so this is the order in which they were
// added.
func flattenDatacenters(dcs []model.Datacenter) ([]map[string]any, error) {
	sorted := slices.SortedFunc(slices.Values(dcs), func(a, b model.Datacenter) int { return cmp.Compare(a.ID, b.ID) })

	out := make([]map[string]any, 0, len(dcs))
	for _, dc := range sorted {
		if dc.Region == nil {
			return nil, fmt.Errorf("the API did not send the region of datacenter %s", dc.Name)
		}
		out = append(out, map[string]any{
			"name":               dc.Name,
			"region":             dc.Region.ExternalID,
			"cidr_block":         dc.CIDRBlock,
			"replication_factor": dc.ReplicationFactor,
			"byoa_id":            dc.BYOAID(),
		})
	}
	return out, nil
}

// flattenNodes returns the database nodes of the datacenters dcs. The API
// sends only ACTIVE datacenters, but the ACTIVE nodes of all datacenters:
// while a datacenter is added or deleted, it is not in dcs, but its nodes
// can be ACTIVE. Vector search nodes are not database nodes. The nodes are
// sorted by datacenter ID, then by node ID, for the same reason as in
// flattenDatacenters.
func flattenNodes(nodes []model.Node, dcs []model.Datacenter) []map[string]any {
	dcNames := make(map[int64]string, len(dcs))
	for _, dc := range dcs {
		dcNames[dc.ID] = dc.Name
	}
	sorted := slices.SortedFunc(slices.Values(nodes), func(a, b model.Node) int {
		return cmp.Or(cmp.Compare(a.DatacenterID, b.DatacenterID), cmp.Compare(a.ID, b.ID))
	})

	out := make([]map[string]any, 0, len(nodes))
	for _, n := range sorted {
		dcName, ok := dcNames[n.DatacenterID]
		if !ok || n.NodeType == model.NodeTypeVectorSearch {
			continue
		}
		var (
			nodeType string
			diskSize int64
		)
		if n.Instance != nil {
			nodeType, diskSize = n.Instance.ExternalID, n.Instance.TotalStorage
		}
		out = append(out, map[string]any{
			"datacenter":           dcName,
			"node_type":            nodeType,
			"node_disk_size":       diskSize,
			"availability_zone_id": n.ZoneID,
			"dns_name":             n.DNS,
			"private_ip":           n.PrivateIP,
			"public_ip":            n.PublicIP,
		})
	}
	return out
}
