package connection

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

func DataSourceClusterConnections() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the connections of a cluster, such as transit gateway attachments and private links, " +
			"also those that this configuration does not manage. " +
			"Clusters in the same network share their connections, so the list can have connections that were created for another cluster. " +
			"It does not have the peerings that `scylladbcloud_vpc_peering` creates: the `scylladbcloud_vpc_peerings` data source lists them.",
		ReadContext: dataSourceClusterConnectionsRead,
		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Cluster ID.",
				Type:        schema.TypeInt,
				Required:    true,
			},
			"connections": {
				Description: "The connections, sorted by ID. The list is empty for a cluster with `enable_vpc_peering = false`, because such a cluster cannot have connections. " +
					"The attributes are the same as in the `scylladbcloud_cluster_connection` resource, with these differences. " +
					"`id` is the ID for `terraform import`. " +
					"`datacenter` is empty if the datacenter is not active. A GCP connection is for all datacenters, and `datacenter` is one of them. " +
					"`type` can also be `AWS_PRIVATE_LINK` or `GCP_PRIVATE_SERVICE_CONNECT`, which the resource does not support. " +
					"For these two types, `external_id` is empty, and `data` has the ID of the service in `servicename` or `serviceattachmentid`. " +
					"The keys of `data` are lowercase. " +
					"A value that is not a string is its JSON text, for example `true`. Use `jsondecode` for a list or an object. " +
					"`status` can also be `INIT`, `PENDING`, `DELETING` or `FAILED`.",
				Type:     schema.TypeList,
				Computed: true,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"id":          {Type: schema.TypeString, Computed: true},
					"name":        {Type: schema.TypeString, Computed: true},
					"datacenter":  {Type: schema.TypeString, Computed: true},
					"type":        {Type: schema.TypeString, Computed: true},
					"status":      {Type: schema.TypeString, Computed: true},
					"external_id": {Type: schema.TypeString, Computed: true},
					"cidrlist":    {Type: schema.TypeList, Computed: true, Elem: &schema.Schema{Type: schema.TypeString}},
					"data":        {Type: schema.TypeMap, Computed: true, Elem: &schema.Schema{Type: schema.TypeString}},
				}},
			},
		},
	}
}

func dataSourceClusterConnectionsRead(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	c := meta.(*scylla.Client)
	clusterID := int64(d.Get("cluster_id").(int))
	const failed = "Cannot read the connections of cluster %d"

	network, err := c.GetClusterNetwork(ctx, clusterID)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	var connections []model.ClusterConnection
	if network.IsPrivate() {
		connections, err = c.ListClusterConnections(ctx, clusterID)
		if err != nil {
			return diagerr.Errorf(err, failed, clusterID)
		}
	}
	// The API does not promise an order.
	slices.SortFunc(connections, func(a, b model.ClusterConnection) int { return cmp.Compare(a.ID, b.ID) })

	dcNames := network.DatacenterNames()
	out := make([]map[string]any, 0, len(connections))
	for _, conn := range connections {
		out = append(out, map[string]any{
			"id":          strconv.FormatInt(conn.ID, 10),
			"name":        conn.Name,
			"datacenter":  dcNames[conn.ClusterDCID],
			"type":        conn.Type,
			"status":      conn.Status,
			"external_id": conn.ExternalID,
			"cidrlist":    conn.CIDRList,
			"data":        schemautils.LowerCaseMapKeys(schemautils.ConvertMapFromConcrete(conn.Data)),
		})
	}

	d.SetId(strconv.FormatInt(clusterID, 10))
	s := schemautils.NewSetter(d)
	s.Set("connections", out)
	return diagerr.Internal(s.Err())
}
