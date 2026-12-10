package cluster

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

// resourceClusterV0 returns the schema of version 0, which providers 1.5 and
// earlier write. The old schemas are only for their state type: the
// attribute names and types must stay as the old providers had them.
func resourceClusterV0() *schema.Resource {
	return &schema.Resource{
		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Computed: true,
				Type:     schema.TypeInt,
			},
			"cloud": {
				Optional: true,
				ForceNew: true,
				Default:  "AWS",
				Type:     schema.TypeString,
			},
			"name": {
				Required: true,
				ForceNew: true,
				Type:     schema.TypeString,
			},
			"region": {
				Required: true,
				ForceNew: true,
				Type:     schema.TypeString,
			},
			"node_count": {
				Required: true,
				ForceNew: true,
				Type:     schema.TypeInt,
			},
			"byoa_id": {
				Optional: true,
				ForceNew: true,
				Type:     schema.TypeInt,
			},
			"user_api_interface": {
				Optional: true,
				ForceNew: true,
				Type:     schema.TypeString,
				Default:  "CQL",
			},
			"alternator_write_isolation": {
				Optional: true,
				ForceNew: true,
				Type:     schema.TypeString,
				Default:  "only_rmw_uses_lwt",
			},
			"node_type": {
				Required: true,
				ForceNew: true,
				Type:     schema.TypeString,
			},
			"node_dns_names": {
				Computed: true,
				Type:     schema.TypeSet,
				Elem:     schema.TypeString,
				Set:      schema.HashString,
			},
			"node_private_ips": {
				Computed: true,
				Type:     schema.TypeSet,
				Elem:     schema.TypeString,
				Set:      schema.HashString,
			},
			"cidr_block": {
				Optional: true,
				Computed: true,
				ForceNew: true,
				Type:     schema.TypeString,
			},
			"scylla_version": {
				Optional: true,
				Computed: true,
				ForceNew: true,
				Type:     schema.TypeString,
			},
			"enable_vpc_peering": {
				Optional: true,
				ForceNew: true,
				Type:     schema.TypeBool,
				Default:  true,
			},
			"enable_dns": {
				Optional: true,
				Type:     schema.TypeBool,
				Default:  true,
			},
			"request_id": {
				Computed: true,
				Type:     schema.TypeInt,
			},
			"datacenter": {
				Computed: true,
				Type:     schema.TypeString,
			},
			"status": {
				Computed: true,
				Type:     schema.TypeString,
			},
		},
	}
}

func resourceClusterUpgradeV0(ctx context.Context, rawState map[string]any, meta any) (map[string]any, error) {
	var (
		scyllaClient         = meta.(*scylla.Client)
		cloud, cloudOK       = rawState["cloud"].(string)
		nodeType, nodeTypeOK = rawState["node_type"].(string)
		region, regionOK     = rawState["region"].(string)
	)

	if !cloudOK {
		return nil, fmt.Errorf(`"cloud" is undefined`)
	}

	if !nodeTypeOK {
		return nil, fmt.Errorf(`"node_type" is undefined`)
	}

	if !regionOK {
		return nil, fmt.Errorf(`"region" is undefined`)
	}

	p := scyllaClient.Meta.ProviderByName(cloud)
	if p == nil {
		return nil, fmt.Errorf(`unrecognized value %q for "cloud"`, cloud)
	}

	mr := p.RegionByName(region)
	if mr == nil {
		return nil, fmt.Errorf(`unrecognized value %q for "region"`, region)
	}

	instances, err := scyllaClient.ListCloudProviderInstancesPerRegion(ctx, p.CloudProvider.ID, mr.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list cloud provider instances for region %q: %s", region, err)
	}

	mi := p.InstanceByNameFromInstances(nodeType, instances)
	if mi == nil {
		return nil, fmt.Errorf(`unrecognized value %q for "node_type"`, nodeType)
	}

	rawState["node_disk_size"] = int(mi.TotalStorage)
	return rawState, nil
}
