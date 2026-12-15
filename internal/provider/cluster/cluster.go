package cluster

import (
	"context"
	"errors"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const (
	clusterRetryTimeout  = 40 * time.Minute
	clusterDeleteTimeout = 90 * time.Minute

	defaultReplicationFactor = 3
)

func castToNestedBlock(raw interface{}) (map[string]interface{}, bool) {
	items, ok := raw.([]interface{})
	if !ok || len(items) == 0 || items[0] == nil {
		return nil, false
	}

	block, ok := items[0].(map[string]interface{})
	return block, ok
}

func isNonEmptyList(raw interface{}) bool {
	items, ok := raw.([]interface{})
	return ok && len(items) > 0
}

func castToStringList(raw interface{}) []string {
	items, ok := raw.([]interface{})
	if !ok || len(items) == 0 {
		return nil
	}

	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			continue
		}
		out = append(out, s)
	}

	return out
}

func ResourceCluster() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceClusterCreate,
		ReadContext:   resourceClusterRead,
		UpdateContext: resourceClusterUpdate,
		DeleteContext: resourceClusterDelete,

		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(clusterRetryTimeout),
			Update: schema.DefaultTimeout(clusterRetryTimeout),
			Delete: schema.DefaultTimeout(clusterDeleteTimeout),
		},

		CustomizeDiff: resourceClusterCustomizeDiff,

		SchemaVersion: 3,

		StateUpgraders: []schema.StateUpgrader{
			{
				Version: 0,
				Type:    resourceClusterV0().CoreConfigSchema().ImpliedType(),
				Upgrade: resourceClusterUpgradeV0,
			},
			{
				Version: 1,
				Type:    resourceClusterV1().CoreConfigSchema().ImpliedType(),
				Upgrade: resourceClusterUpgradeV1,
			},
			{
				Version: 2,
				Type:    resourceClusterV2().CoreConfigSchema().ImpliedType(),
				Upgrade: resourceClusterUpgradeV2,
			},
		},

		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Description: "The computed cluster ID.",
				Computed:    true,
				Type:        schema.TypeInt,
			},
			"cloud": {
				Description: "The cloud provider. Accepted values: AWS, GCP.",
				Optional:    true,
				ForceNew:    true,
				Default:     "AWS",
				Type:        schema.TypeString,
			},
			"name": {
				Description: "The name of the cluster. A change renames the cluster in place. " +
					"The cluster must be `ACTIVE` for a rename.",
				Required: true,
				Type:     schema.TypeString,
			},
			"region": {
				Description: "The cloud region to deploy the cluster in (e.g. us-east-1).",
				Required:    true,
				ForceNew:    true,
				Type:        schema.TypeString,
			},
			"node_count": {
				Description: "The last retrieved number of nodes.",
				Computed:    true,
				Type:        schema.TypeInt,
			},
			"min_nodes": {
				Description: "Minimum number of nodes in the cluster. Required for Standard clusters. " +
					"Must be at least 3 and a multiple of `replication_factor`, because each rack gets the same number of nodes. " +
					"Must not be set when the scaling block is present, in which case it reads back as `0` and `node_count` reports the number of nodes the cluster currently runs. " +
					"Increasing this value scales the cluster out; decreasing it scales the cluster in. Either operation takes effect immediately on `terraform apply` and does not force cluster re-creation.",
				Optional:         true,
				Type:             schema.TypeInt,
				ConflictsWith:    []string{"scaling"},
				ValidateDiagFunc: validateMinNodesDiag,
			},
			"replication_factor": {
				Description: "The number of copies of each row. ScyllaDB Cloud also uses it as the number of racks in the datacenter. " +
					"Applies to Standard and X Cloud clusters. Defaults to 3. ScyllaDB Cloud sets the maximum. " +
					"You can set it only when the cluster is created, so a change replaces the cluster.",
				Optional:         true,
				Computed:         true,
				Type:             schema.TypeInt,
				ValidateDiagFunc: validateReplicationFactorDiag,
			},
			"byoa_id": {
				Description: "The ID of your cloud account (BYOA) in ScyllaDB Cloud, on AWS or GCP. The cluster runs in this account.",
				Optional:    true,
				ForceNew:    true,
				Type:        schema.TypeInt,
			},
			"user_api_interface": {
				Description:      "The type of user API interface. Valid values are CQL or ALTERNATOR.",
				Optional:         true,
				ForceNew:         true,
				Type:             schema.TypeString,
				Default:          "CQL",
				ValidateDiagFunc: validation.ToDiagFunc(emptyOr(validation.StringInSlice([]string{"CQL", "ALTERNATOR"}, false))),
			},
			"alternator_write_isolation": {
				Description: "The write isolation policy. Used only for the ALTERNATOR API interface. " +
					"Valid values are forbid, only_rmw_uses_lwt and always.",
				Optional: true,
				ForceNew: true,
				Type:     schema.TypeString,
				Default:  "only_rmw_uses_lwt",
				// A CQL cluster does not use the value, so a change must not
				// replace it. An imported CQL cluster has no value in state.
				DiffSuppressFunc: func(_, _, _ string, d *schema.ResourceData) bool {
					return d.Get("user_api_interface").(string) != "ALTERNATOR"
				},
			},
			"node_type": {
				Description: "The instance type for cluster nodes (e.g. i8g.large). Required for Standard clusters. " +
					"Must not be set when the scaling block is present, in which case it reads back as empty: " +
					"the control plane picks the instance from the scaling policy and changes it as the cluster scales.",
				Optional:      true,
				ForceNew:      true,
				Type:          schema.TypeString,
				ConflictsWith: []string{"scaling"},
			},
			"scaling": {
				Description: "Defines the autoscaling policy for an X Cloud cluster. Mutually exclusive with `node_type` and `min_nodes`. " +
					"When present, the control plane manages scaling automatically based on the policy defined below.",
				Optional:      true,
				Type:          schema.TypeList,
				MaxItems:      1,
				ConflictsWith: []string{"min_nodes", "node_type"},
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"instance_families": {
						Description: `Instance families to use for autoscaling (e.g. ["i8g"]). X Cloud scales within one predefined instance family. ` +
							`Manually restricting the cluster to a narrow set of instance types can limit the effectiveness of the autoscaling engine. ` +
							`Either instance_families or instance_types should be used.`,
						Optional: true,
						Type:     schema.TypeList,
						MinItems: 1,
						Elem:     &schema.Schema{Type: schema.TypeString},
					},
					"instance_types": {
						Description: `Instance types to use for autoscaling (e.g. ["i8g.large", "i8g.xlarge"]). ` +
							`Consider using instance_families instead. Either instance_families or instance_types should be used.`,
						Optional: true,
						Type:     schema.TypeList,
						MinItems: 1,
						Elem:     &schema.Schema{Type: schema.TypeString},
					},
					"storage_policy": {
						Description: "Controls storage-based autoscaling.",
						Optional:    true,
						Type:        schema.TypeList,
						MaxItems:    1,
						Elem: &schema.Resource{Schema: map[string]*schema.Schema{
							"min_gb": {
								Description: "Minimum physical storage, in gigabytes, to keep provisioned across the cluster. " +
									"The cluster will not scale below this threshold. Set to 0 for no minimum.",
								Required: true,
								Type:     schema.TypeInt,
							},
							"target_utilization": {
								Description: "Target storage utilization as a fraction (e.g. 0.75 = 75%). " +
									"The autoscaler adds or removes capacity to maintain this level. ScyllaDB Cloud accepts values from 0.7 to 0.9. " +
									"For write-intensive workloads, values below 0.85 are recommended to provide headroom before the autoscaler triggers.",
								Required:         true,
								Type:             schema.TypeFloat,
								ValidateDiagFunc: validateScalingTargetUtilizationDiag,
							},
						}},
					},
					"vcpu_policy": {
						Description: "Controls compute-based autoscaling.",
						Optional:    true,
						Type:        schema.TypeList,
						MaxItems:    1,
						Elem: &schema.Resource{Schema: map[string]*schema.Schema{
							"min": {
								Description: "Minimum vCPU count to maintain across the cluster. The cluster will not scale below this compute baseline. " +
									"Set to 0 for no minimum.",
								Required: true,
								Type:     schema.TypeInt,
							},
						}},
					},
				}},
			},
			"node_dns_names": {
				Description: "The DNS names of the cluster nodes. ScyllaDB Cloud gives a DNS name only to some nodes, so the set can have fewer items than `node_count`.",
				Computed:    true,
				Type:        schema.TypeSet,
				Elem:        schema.TypeString,
				Set:         schema.HashString,
			},
			"node_private_ips": {
				Description: "The cluster nodes private IP addresses.",
				Computed:    true,
				Type:        schema.TypeSet,
				Elem:        schema.TypeString,
				Set:         schema.HashString,
			},
			"cidr_block": {
				Description:      "The CIDR block for the cluster network, for example `172.31.0.0/16`.",
				Optional:         true,
				Computed:         true,
				ForceNew:         true,
				Type:             schema.TypeString,
				ValidateDiagFunc: validation.ToDiagFunc(emptyOr(validation.IsCIDR)),
			},
			"scylla_version": {
				Description: "Scylla version. The latest version will be used by default.",
				Optional:    true,
				Computed:    true,
				ForceNew:    true,
				Type:        schema.TypeString,
			},
			"enable_vpc_peering": {
				Description: "Whether the cluster uses private IP addresses only. Defaults to true. If true, clients can connect to the cluster only through a private connection, such as a `scylladbcloud_vpc_peering` or a `scylladbcloud_cluster_connection` (VPC peering, or a transit gateway on AWS). If false, the nodes get public IP addresses. Changing it replaces the cluster.",
				Optional:    true,
				ForceNew:    true,
				Type:        schema.TypeBool,
				Default:     true,
			},
			"enable_dns": {
				Description: "Whether to enable DNS for the cluster.",
				Optional:    true,
				ForceNew:    true,
				Type:        schema.TypeBool,
				Default:     true,
			},
			"request_id": {
				Description: "The cluster creation request ID.",
				Computed:    true,
				Type:        schema.TypeInt,
			},
			"datacenter": {
				Description: "The computed cluster datacenter name.",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"status": {
				Description: "The cluster status from the API, for example `ACTIVE`. The provider sets `CREATE_FAILED` itself when the create request of the cluster failed. Destroy or replace a cluster with this status. A cluster deleted outside Terraform leaves the state when its delete is complete, and the next plan creates it again.",
				Computed:    true,
				Type:        schema.TypeString,
			},
			"ca_certificate": {
				Description: "The PEM-encoded CA certificate used to verify TLS (client-to-node encrypted) " +
					"connections to the cluster. Empty if in-transit encryption is not enabled.",
				Computed: true,
				Type:     schema.TypeString,
			},
			"client_encryption_mode": {
				Description: "Whether clients must use encrypted (TLS) connections to the cluster. " +
					"`required`: the cluster accepts only TLS connections. " +
					"`optional`: the cluster accepts TLS and plaintext connections. " +
					"A change applies in place, with a rolling restart of the nodes. " +
					"On a new cluster, `required` adds a rolling restart of all nodes after the create. " +
					"The create then takes much longer, and the time grows with the number of nodes. " +
					"For a large cluster, set a larger `timeouts.create`. " +
					"If you do not set it, the cluster keeps its current value, and the attribute shows it. " +
					"The attribute can also show `disabled` (plaintext connections only), which you cannot set.",
				Optional:         true,
				Computed:         true,
				Type:             schema.TypeString,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{encryptionModeRequired, encryptionModeOptional}, false)),
			},
			"node_disk_size": {
				Description: "The disk size in gigabytes of the node. " +
					"Must not be set when the scaling block is present, in which case it reads back as `0`: " +
					"the control plane picks the instance from the scaling policy and changes it as the cluster scales.",
				ForceNew:      true,
				Optional:      true,
				Computed:      true,
				Type:          schema.TypeInt,
				ConflictsWith: []string{"scaling"},
			},
			"availability_zone_ids": {
				Description: `Availability zone IDs where cluster nodes are provisioned (e.g. ["use1-az1", "use1-az4", "use1-az5"]). ` +
					`Each rack goes in one zone, and the number of racks is the replication factor. ` +
					`Provide at most replication_factor distinct zone IDs. With fewer zones than racks, some zones get more than one rack. ` +
					`If omitted, zones are selected automatically. After refreshing state with terraform refresh, ` +
					`you can read back the IDs that were assigned.`,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Type:     schema.TypeSet,
				Elem:     &schema.Schema{Type: schema.TypeString},
			},
			"backup_retention_days": {
				Description: "The number of days to retain backups after deleting the cluster between 0 and 60. " +
					"If set to 0, backups are deleted immediately. " +
					"Defaults to 1 to prevent accidental data loss.",
				Optional:         true,
				Type:             schema.TypeInt,
				Default:          1,
				ValidateDiagFunc: validateBackupRetentionDaysDiag,
			},
			"encryption_at_rest": {
				Description: "Configures database-level encryption at rest. The key provider is derived from " +
					"the `cloud` attribute. Encryption at rest can only be configured when the cluster is " +
					"created, so changing any field in this block replaces the cluster. " +
					"New clusters are encrypted with a ScyllaDB-managed key by default. The block is " +
					"needed to opt out with `enabled = false` or to point at a customer-managed key. " +
					"Existing clusters are never modified.",
				Optional: true,
				Computed: true,
				ForceNew: true,
				Type:     schema.TypeList,
				MaxItems: 1,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"enabled": {
						Description: "Whether the cluster data is encrypted at rest. Defaults to true; set it " +
							"to false to create the cluster unencrypted.",
						Optional: true,
						ForceNew: true,
						Default:  true,
						Type:     schema.TypeBool,
					},
					"key_id": {
						Description: "The ID of a customer-managed key pre-created in the ScyllaDB Cloud portal " +
							"(e.g. `key-deadbeef`). Leave it unset to let ScyllaDB Cloud manage the key.",
						Optional: true,
						Computed: true,
						ForceNew: true,
						Type:     schema.TypeString,
					},
					"provider": {
						Description: "The key provider resolved by the API: `scylla-aws` or `scylla-gcp` for a " +
							"ScyllaDB-managed key, `aws` or `gcp` for a customer-managed one. " +
							"Empty if encryption at rest is not enabled.",
						Computed: true,
						Type:     schema.TypeString,
					},
				}},
			},
		},
	}
}

func resourceClusterDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, diags := diagerr.ParseID(d.Id(), "cluster")
	if diags != nil {
		return diags
	}

	name, ok := d.GetOk("name")
	if !ok {
		return diagerr.WithAction(errors.New("the state has no cluster name, and the API needs it to delete the cluster"),
			"Run terraform refresh. Then try again.", "Cannot delete cluster %d", clusterID)
	}

	backupRetentionDays := d.Get("backup_retention_days").(int)

	if err := c.DeleteClusterAndWait(ctx, clusterID, name.(string), backupRetentionDays); err != nil {
		return diagerr.Errorf(err, "Cannot delete cluster %d", clusterID)
	}

	return nil
}
