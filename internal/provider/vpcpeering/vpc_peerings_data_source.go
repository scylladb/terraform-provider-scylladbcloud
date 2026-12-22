package vpcpeering

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func DataSourceVPCPeerings() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the VPC peerings of a cluster, also those that this configuration does not manage. " +
			"Clusters in the same network share their peerings, so the list can have peerings that were created for another cluster. " +
			"It does not have the peerings that `scylladbcloud_cluster_connection` creates: the `scylladbcloud_cluster_connections` data source lists them.",
		ReadContext: dataSourceVPCPeeringsRead,
		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Cluster ID.",
				Type:        schema.TypeInt,
				Required:    true,
			},
			"vpc_peerings": {
				Description: "The VPC peerings, sorted by ID. The list is empty for a cluster with `enable_vpc_peering = false`, because such a cluster cannot have peerings. " +
					"The attributes are the same as in the `scylladbcloud_vpc_peering` resource, with these differences. " +
					"`datacenter` is empty if the datacenter is not active. A GCP peering is for all datacenters, and `datacenter` is one of them. " +
					"`peer_region` is empty for GCP. `network_link` is empty for AWS. " +
					"`status` is `PENDING_ACCEPTANCE` until the peer side accepts (AWS) or creates (GCP) the peering, and then `ACTIVE`. " +
					"It stays `ACTIVE` if the peer side deletes the peering later. `INACTIVE` is a peering that was turned off. " +
					"`INITIATING_REQUEST`, `PROVISIONING` and `DELETING` are temporary. `REJECTED`, `EXPIRED`, `FAILED` and `MISMATCHED` show a problem.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"vpc_peering_id":   {Type: schema.TypeInt, Computed: true},
					"connection_id":    {Type: schema.TypeString, Computed: true},
					"datacenter":       {Type: schema.TypeString, Computed: true},
					"peer_vpc_id":      {Type: schema.TypeString, Computed: true},
					"peer_account_id":  {Type: schema.TypeString, Computed: true},
					"peer_region":      {Type: schema.TypeString, Computed: true},
					"peer_cidr_blocks": {Type: schema.TypeList, Computed: true, Elem: &schema.Schema{Type: schema.TypeString}},
					"allow_cql":        {Type: schema.TypeBool, Computed: true},
					"network_link":     {Type: schema.TypeString, Computed: true},
					"status":           {Type: schema.TypeString, Computed: true},
				}},
			},
		},
	}
}

func dataSourceVPCPeeringsRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	clusterID := int64(d.Get("cluster_id").(int))
	const failed = "Cannot read the VPC peerings of cluster %d"

	network, err := c.GetClusterNetwork(ctx, clusterID)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	var peerings []model.VPCPeering
	if network.IsPrivate() {
		peerings, err = c.ListClusterVPCPeerings(ctx, clusterID)
		if err != nil {
			return diagerr.Errorf(err, failed, clusterID)
		}
	}
	// The API does not promise an order.
	slices.SortFunc(peerings, func(a, b model.VPCPeering) int { return cmp.Compare(a.ID, b.ID) })

	dcNames := network.DatacenterNames()
	out := make([]map[string]any, 0, len(peerings))
	for _, p := range peerings {
		networkLink := ""
		if p.ProjectID != "" {
			networkLink = p.NetworkLink()
		}
		out = append(out, map[string]any{
			"vpc_peering_id":   p.ID,
			"connection_id":    p.ExternalID,
			"datacenter":       dcNames[p.DatacenterID],
			"peer_vpc_id":      p.VPCID,
			"peer_account_id":  p.OwnerID,
			"peer_region":      p.Region,
			"peer_cidr_blocks": p.CIDRList,
			"allow_cql":        p.AllowCQL,
			"network_link":     networkLink,
			"status":           p.Status,
		})
	}

	d.SetId(strconv.FormatInt(clusterID, 10))
	s := schemautils.NewSetter(d)
	s.Set("vpc_peerings", out)
	return diagerr.Internal(s.Err())
}
