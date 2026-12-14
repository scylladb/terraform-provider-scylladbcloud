package serverless

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

const (
	serverlessClusterRetryTimeout    = 40 * time.Minute
	serverlessClusterDeleteTimeout   = 90 * time.Minute
	serverlessClusterRetryDelay      = 5 * time.Second
	serverlessClusterRetryMinTimeout = 15 * time.Second
	serverlessClusterPollInterval    = 10 * time.Second
)

func ResourceServerlessCluster() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceServerlessClusterCreate,
		ReadContext:   resourceServerlessClusterRead,
		UpdateContext: resourceServerlessClusterUpdate,
		DeleteContext: resourceServerlessClusterDelete,

		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(serverlessClusterRetryTimeout),
			Update: schema.DefaultTimeout(serverlessClusterRetryTimeout),
			Delete: schema.DefaultTimeout(serverlessClusterDeleteTimeout),
		},

		Description: "**Deprecated.** This resource will be removed in " + removalVersion + "." +
			" Before you upgrade, create a `scylladbcloud_cluster`, move your data to it, and remove this resource." +
			" A `scylladbcloud_cluster` cannot take over a serverless cluster." +
			" Removing this resource deletes the serverless cluster.",
		DeprecationMessage: "scylladbcloud_serverless_cluster is deprecated and will be removed in " + removalVersion + "." +
			" Before you upgrade, create a scylladbcloud_cluster, move your data to it, and remove this resource." +
			" A scylladbcloud_cluster cannot take over a serverless cluster." +
			" Removing this resource deletes the serverless cluster.",

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Serverless cluster id",
				Computed:    true,
				Type:        schema.TypeInt,
				Required:    false,
				Optional:    true,
			},
			"name": {
				Description: "Serverless cluster name",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeString,
			},
			"free_tier": {
				Description: "Whether a cluster is in a free tier",
				Default:     true,
				Type:        schema.TypeBool,
				Optional:    true,
				ForceNew:    true,
			},
			"enable_dns": {
				Description: "Whether to enable CNAME for seed nodes",
				Optional:    true,
				Type:        schema.TypeBool,
				// NOTE(rjeczalik): ForceNew is commented out here, otherwise
				// internal provider validate fails due to all the attrs
				// being ForceNew; Scylla Cloud API does not allow for
				// updating existing clusters, thus update the implementation
				// always returns a non-nil error.
				// ForceNew: true,
				Default: true,
			},
			"units": {
				Description: "Processing units",
				Default:     0,
				Type:        schema.TypeInt,
				Optional:    true,
				ForceNew:    true,
			},
			"hours": {
				Description: "Hours for cluster to last",
				Default:     0,
				Type:        schema.TypeInt,
				Optional:    true,
				ForceNew:    true,
			},
		},
	}
}

func resourceServerlessClusterCreate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		hours    string
		units    int
		err      error
		c        = meta.(*scylla.Client)
		freeTier = d.Get("free_tier").(bool)
	)

	if freeTier {
		units = d.Get("units").(int)
		intHours := d.Get("hours").(int)
		if intHours != 0 {
			hours = strconv.Itoa(intHours) + "h"
		}
	}

	r := &model.ClusterCreateRequest{
		ClusterName:          d.Get("name").(string),
		BroadcastType:        "PUBLIC",
		CidrBlock:            "172.31.0.0/16",
		CloudProviderID:      1,
		AccountCredentialID:  1,
		RegionID:             1,
		ReplicationFactor:    3,
		NumberOfNodes:        3,
		UserAPIInterface:     "CQL",
		InstanceID:           74,
		FreeTier:             freeTier,
		EnableDNSAssociation: d.Get("enable_dns").(bool),
		Provisioning:         "serverless",
		ProcessingUnits:      units,
		Expiration:           hours,
	}

	cr, err := c.CreateCluster(ctx, r)
	if err != nil {
		return diagerr.Errorf(err, "Cannot create serverless cluster %q", r.ClusterName)
	}

	if err := c.AwaitClusterRequest(ctx, cr.ID); err != nil {
		return diagerr.Errorf(err, "Cannot complete the create of serverless cluster %d", cr.ClusterID)
	}

	cluster, err := c.GetCluster(ctx, cr.ClusterID)
	if err != nil {
		return diagerr.Errorf(err, "Cannot read serverless cluster %d", cr.ClusterID)
	}

	d.SetId(strconv.Itoa(int(cluster.ID)))
	return diagerr.Internal(schemautils.Set(d, "cluster_id", int(cluster.ID)))
}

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

func resourceServerlessClusterRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, diags := diagerr.ParseID(d.Id(), "serverless cluster")
	if diags != nil {
		return diags
	}

	reqs, err := c.ListClusterRequest(
		ctx,
		clusterID,
		scylla.ListClusterRequestParams{Type: "CREATE_CLUSTER"},
	)
	switch {
	case stopIfDeleted(d, nil, err):
		return nil
	case err != nil:
		return diagerr.Errorf(err, "Cannot read the create request of serverless cluster %d", clusterID)
	case len(reqs) != 1:
		return diagerr.WithAction(fmt.Errorf("the API sent %d create requests, but a cluster has 1", len(reqs)),
			diagerr.Support, "Cannot read the create request of serverless cluster %d", clusterID)
	}

	if reqs[0].Status != "COMPLETED" {
		switch err := c.AwaitClusterRequest(ctx, reqs[0].ID); {
		case stopIfDeleted(d, nil, err):
			return nil
		case err != nil:
			return diagerr.Errorf(err, "Cannot complete the create of serverless cluster %d", clusterID)
		}
	}

	cluster, err := c.GetCluster(ctx, clusterID)
	switch {
	case stopIfDeleted(d, cluster, err):
		return nil
	case err != nil:
		return diagerr.Errorf(err, "Cannot read serverless cluster %d", clusterID)
	}

	d.SetId(strconv.Itoa(int(cluster.ID)))
	return diagerr.Internal(schemautils.Set(d, "cluster_id", int(cluster.ID)))
}

func resourceServerlessClusterUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	// Scylla Cloud API does not support updating a serverless cluster,
	// thus the update always fails
	return diagerr.WithAction(errors.New("the API cannot change a serverless cluster"),
		"Change the configuration back, or replace the serverless cluster.",
		"Cannot update serverless cluster %s", d.Id())
}

func resourceServerlessClusterDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, diags := diagerr.ParseID(d.Id(), "serverless cluster")
	if diags != nil {
		return diags
	}

	const failed = "Cannot delete serverless cluster %d"

	name, ok := d.GetOk("name")
	if !ok {
		return diagerr.WithAction(errors.New("the state has no cluster name, and the API needs it to delete the cluster"),
			"Run terraform refresh. Then try again.", failed, clusterID)
	}

	r, err := c.DeleteCluster(ctx, clusterID, name.(string), 0)
	if err != nil {
		// A delete after an unclear error is not sent again, so the next
		// destroy can find the cluster already deleted.
		if scylla.IsDeletedErr(err) {
			return nil
		}
		return diagerr.Errorf(err, failed, clusterID)
	}

	if !strings.EqualFold(r.Status, "QUEUED") && !strings.EqualFold(r.Status, "IN_PROGRESS") && !strings.EqualFold(r.Status, "COMPLETED") {
		return diagerr.WithAction(fmt.Errorf("delete request %d has status %s", r.ID, r.Status), diagerr.Retry, failed, clusterID)
	}

	return nil
}
