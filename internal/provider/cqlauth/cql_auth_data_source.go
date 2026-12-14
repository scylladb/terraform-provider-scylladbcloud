package cqlauth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func DataSourceCQLAuth() *schema.Resource {
	return &schema.Resource{
		ReadWithoutTimeout: dataSourceCQLAuthRead,

		Timeouts: &schema.ResourceTimeout{
			Read: schema.DefaultTimeout(20 * time.Minute),
		},

		// Keep version 1 with no upgrader. Terraform does not upgrade data
		// source state, but "terraform show -json" and remote state writes
		// fail when the state version is not equal to this version.
		SchemaVersion: 1,

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "Cluster ID",
				Type:        schema.TypeInt,
				Required:    true,
				ValidateDiagFunc: func(v any, _ cty.Path) diag.Diagnostics {
					if v.(int) < 1 {
						return diag.Errorf("cluster_id must be greater than 0")
					}
					return nil
				},
			},
			"datacenter": {
				Description: "Datacenter",
				Type:        schema.TypeString,
				Computed:    true,
				Optional:    true,
			},
			"cluster_name": {
				Description: "Cluster name",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"dns": {
				Description: "Use DNS names for seeds",
				Optional:    true,
				Default:     true,
				Type:        schema.TypeBool,
			},
			"seeds": {
				Description: "Comma-separate seed node addresses",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"username": {
				Description: "CQL username",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"password": {
				Description: "CQL password",
				Computed:    true,
				Sensitive:   true,
				Type:        schema.TypeString,
			},
		},
	}
}

func dataSourceCQLAuthRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	var (
		c         = meta.(*scylla.Client)
		clusterID = int64(d.Get("cluster_id").(int))
		dcName    = d.Get("datacenter").(string)
		dns       = d.Get("dns").(bool)
	)

	const failed = "Cannot read the connection details of cluster %d"

	cluster, err := c.GetCluster(ctx, clusterID)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	conn, err := c.Connect(ctx, clusterID)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	dc, err := getConnectionDCByName(conn, dcName)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	seeds, err := getSeeds(dns, dc, conn)
	if err != nil {
		return diagerr.Errorf(err, failed, clusterID)
	}

	d.SetId(seeds)
	s := schemautils.NewSetter(d)
	s.Set("cluster_name", cluster.ClusterName)
	s.Set("datacenter", dc.Name)
	s.Set("username", conn.Credentials.Username)
	s.Set("password", conn.Credentials.Password)
	s.Set("seeds", seeds)
	return diagerr.Internal(s.Err())
}

func getSeeds(dns bool, dc *model.DatacenterConnection, conn *model.ClusterConnectionInformation) (string, error) {
	if dns {
		if len(dc.DNS) == 0 {
			return "", diagerr.Config(fmt.Errorf(`the API sent no DNS names for datacenter %q: set "dns" to false to get the IP addresses`, dc.Name))
		}

		return strings.Join(dc.DNS, ","), nil
	}
	if strings.EqualFold(conn.BroadcastType, "PRIVATE") {
		if len(dc.PrivateIP) == 0 {
			return "", fmt.Errorf("the API sent no private IP addresses for datacenter %q", dc.Name)
		}

		return strings.Join(dc.PrivateIP, ","), nil
	}
	if len(dc.PublicIP) == 0 {
		return "", fmt.Errorf("the API sent no public IP addresses for datacenter %q", dc.Name)
	}

	return strings.Join(dc.PublicIP, ","), nil
}

func getConnectionDCByName(conn *model.ClusterConnectionInformation, dcName string) (*model.DatacenterConnection, error) {
	if len(conn.Datacenters) == 0 {
		return nil, errors.New("the API sent no datacenters for the cluster")
	}

	if dcName == "" {
		return &conn.Datacenters[0], nil
	}

	for _, connDC := range conn.Datacenters {
		if strings.EqualFold(dcName, connDC.Name) {
			return &connDC, nil
		}
	}
	return nil, diagerr.Config(fmt.Errorf("the cluster has no datacenter %q", dcName))
}
