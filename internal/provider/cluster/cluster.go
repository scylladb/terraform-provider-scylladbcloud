package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const (
	clusterRetryTimeout  = 40 * time.Minute
	clusterDeleteTimeout = 90 * time.Minute

	defaultReplicationFactor = 3
)

// validateMinNodesDiag checks the smallest Standard cluster that ScyllaDB
// Cloud creates, for every replication factor. The check against the
// replication factor is in validateMinNodes, because it needs other
// attributes.
func validateMinNodesDiag(v interface{}, _ cty.Path) diag.Diagnostics {
	value := v.(int)
	if value < 3 {
		return diag.Errorf("min_nodes must be at least 3, got %d", value)
	}
	return nil
}

// validateMinNodes checks that min_nodes is a multiple of the replication
// factor. ScyllaDB Cloud puts the same number of nodes in each rack, and the
// replication factor is the number of racks.
func validateMinNodes(minNodes, replicationFactor int) error {
	if minNodes%replicationFactor != 0 {
		return fmt.Errorf("min_nodes must be a multiple of replication_factor (%d), got %d", replicationFactor, minNodes)
	}
	return nil
}

// validateConfiguredMinNodes checks the configured min_nodes against the
// replication factor that the cluster has or gets. It does no check when a
// value is not known.
func validateConfiguredMinNodes(d *schema.ResourceDiff) error {
	config := d.GetRawConfig()
	if config.IsNull() || !config.IsKnown() {
		// Destroy plan condition.
		return nil
	}

	minNodes, ok := knownInt(config.GetAttr("min_nodes"))
	if !ok {
		return nil
	}

	replicationFactor, ok := plannedReplicationFactor(d, config.GetAttr("replication_factor"))
	if !ok {
		return nil
	}

	return validateMinNodes(minNodes, replicationFactor)
}

// validateConfiguredAvailabilityZones checks that the configured zones are not
// more than the replication factor. ScyllaDB Cloud makes one rack for each
// replication factor and gives the racks to the zones in turn. A zone after
// the last rack gets no rack and does not come back in a read. Then every plan
// replaces the cluster, because availability_zone_ids is ForceNew. It does no
// check when a value is not known.
func validateConfiguredAvailabilityZones(d *schema.ResourceDiff) error {
	config := d.GetRawConfig()
	if config.IsNull() || !config.IsKnown() {
		// Destroy plan condition.
		return nil
	}

	zones := config.GetAttr("availability_zone_ids")
	if zones.IsNull() || !zones.IsWhollyKnown() {
		return nil
	}

	replicationFactor, ok := plannedReplicationFactor(d, config.GetAttr("replication_factor"))
	if !ok {
		return nil
	}

	if n := zones.LengthInt(); n > replicationFactor {
		return fmt.Errorf(
			"availability_zone_ids must have at most replication_factor (%d) zones, got %d; "+
				"ScyllaDB Cloud puts no rack in the additional zones",
			replicationFactor, n,
		)
	}
	return nil
}

// alternatorWriteIsolations are the values of alternator_write_isolation that
// the API accepts for a new ALTERNATOR cluster.
var alternatorWriteIsolations = []string{"forbid", "only_rmw_uses_lwt", "always"}

// validateAlternatorWriteIsolation checks alternator_write_isolation of a new
// ALTERNATOR cluster, as the API does. An old cluster can have other values,
// such as an empty one.
func validateAlternatorWriteIsolation(d *schema.ResourceDiff) error {
	config := d.GetRawConfig()
	if config.IsNull() || !config.IsKnown() || d.Id() != "" {
		return nil
	}
	if !config.GetAttr("user_api_interface").IsKnown() || !config.GetAttr("alternator_write_isolation").IsKnown() {
		return nil
	}
	if d.Get("user_api_interface").(string) != "ALTERNATOR" {
		return nil
	}
	isolation := d.Get("alternator_write_isolation").(string)
	if slices.Contains(alternatorWriteIsolations, isolation) {
		return nil
	}
	return fmt.Errorf("expected alternator_write_isolation to be one of %q for an ALTERNATOR cluster, got %q",
		alternatorWriteIsolations, isolation)
}

// emptyOr accepts an empty string, which the create does not send, and checks
// other values with f.
func emptyOr(f func(any, string) ([]string, []error)) func(any, string) ([]string, []error) {
	return func(v any, k string) ([]string, []error) {
		if s, ok := v.(string); ok && s == "" {
			return nil, nil
		}
		return f(v, k)
	}
}

// plannedReplicationFactor returns the replication factor from the config. If
// the config has no value, it returns the default for a new cluster and the
// state value for an existing one. State from older versions has no value.
func plannedReplicationFactor(d *schema.ResourceDiff, configured cty.Value) (int, bool) {
	switch {
	case !configured.IsKnown():
		return 0, false
	case !configured.IsNull():
		return knownInt(configured)
	case d.Id() == "":
		return defaultReplicationFactor, true
	}

	rf := d.Get("replication_factor").(int)
	return rf, rf > 0
}

func knownInt(v cty.Value) (int, bool) {
	if v.IsNull() || !v.IsKnown() {
		return 0, false
	}
	i, _ := v.AsBigFloat().Int64()
	return int(i), true
}

func validateReplicationFactorDiag(v interface{}, _ cty.Path) diag.Diagnostics {
	if value := v.(int); value < 1 {
		return diag.Errorf("replication_factor must be at least 1, got %d", value)
	}
	return nil
}

func validateScalingTargetUtilizationDiag(v interface{}, _ cty.Path) diag.Diagnostics {
	value := v.(float64)
	if value <= 0.0 || value > 0.9 {
		return diag.Errorf("target_utilization must be greater than 0.0 and less than or equal to 0.9, got %v", value)
	}
	return nil
}

func validateBackupRetentionDaysDiag(v interface{}, _ cty.Path) diag.Diagnostics {
	value := v.(int)
	if value < 0 || value > 60 {
		return diag.Errorf("backup_retention_days must be between 0 and 60, got %d", value)
	}
	return nil
}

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

func expandScaling(raw interface{}, region string, instances []model.CloudProviderInstance, cloudProvider *scylla.CloudProvider) (*model.Scaling, error) {
	block, ok := castToNestedBlock(raw)
	if !ok {
		return nil, nil
	}

	scaling := &model.Scaling{
		InstanceFamilies: castToStringList(block["instance_families"]),
	}

	for _, family := range scaling.InstanceFamilies {
		if err := lookupInstanceFamily(cloudProvider, instances, region, family); err != nil {
			return nil, err
		}
	}

	if instanceTypes := castToStringList(block["instance_types"]); len(instanceTypes) > 0 {
		scaling.InstanceTypeIDs = make([]int64, 0, len(instanceTypes))
		for _, instanceType := range instanceTypes {
			instance, err := lookupInstanceType(cloudProvider, instances, region, instanceType)
			if err != nil {
				return nil, err
			}
			scaling.InstanceTypeIDs = append(scaling.InstanceTypeIDs, instance.ID)
		}
	}

	if storagePolicy, ok := castToNestedBlock(block["storage_policy"]); ok {
		if scaling.Policies == nil {
			scaling.Policies = &model.ScalingPolicies{}
		}
		scaling.Policies.Storage = &model.ScalingStoragePolicy{
			Min:               int64(storagePolicy["min_gb"].(int)),
			TargetUtilization: storagePolicy["target_utilization"].(float64),
		}
	}

	if vcpuPolicy, ok := castToNestedBlock(block["vcpu_policy"]); ok {
		if scaling.Policies == nil {
			scaling.Policies = &model.ScalingPolicies{}
		}
		scaling.Policies.VCPU = &model.ScalingVCPUPolicy{
			Min: int64(vcpuPolicy["min"].(int)),
		}
	}

	if !scaling.Enabled() {
		return nil, nil
	}
	scaling.Mode = model.ScalingXCloud

	return scaling, nil
}

func flattenScaling(raw *model.Scaling, instances []model.CloudProviderInstance, cloudProvider *scylla.CloudProvider) ([]map[string]interface{}, error) {
	if raw == nil || !raw.Enabled() {
		return []map[string]interface{}{}, nil
	}

	block := map[string]interface{}{}

	if len(raw.InstanceFamilies) > 0 {
		block["instance_families"] = raw.InstanceFamilies
	}

	if len(raw.InstanceTypeIDs) > 0 {
		instanceTypes := make([]string, 0, len(raw.InstanceTypeIDs))
		for _, id := range raw.InstanceTypeIDs {
			instance := cloudProvider.InstanceByIDFromInstances(id, instances)
			if instance == nil {
				return nil, fmt.Errorf("unexpected scaling instance type ID %d", id)
			}
			instanceTypes = append(instanceTypes, instance.ExternalID)
		}
		block["instance_types"] = instanceTypes
	}

	if raw.Policies != nil {
		if raw.Policies.Storage != nil {
			block["storage_policy"] = []map[string]interface{}{{
				"min_gb":             int(raw.Policies.Storage.Min),
				"target_utilization": raw.Policies.Storage.TargetUtilization,
			}}
		}
		if raw.Policies.VCPU != nil {
			block["vcpu_policy"] = []map[string]interface{}{{
				"min": int(raw.Policies.VCPU.Min),
			}}
		}
	}

	return []map[string]interface{}{block}, nil
}

// encryptionKeyProviders maps the cloud provider name to the pair of
// encryption-at-rest key providers the API accepts.
var encryptionKeyProviders = map[string]struct{ scyllaManaged, customerManaged string }{
	"aws": {model.EncryptionProviderScyllaAWS, model.EncryptionProviderAWS},
	"gcp": {model.EncryptionProviderScyllaGCP, model.EncryptionProviderGCP},
}

func isCustomerManagedKeyProvider(provider string) bool {
	return provider == model.EncryptionProviderAWS || provider == model.EncryptionProviderGCP
}

// expandEncryptionAtRest derives the API request object from the
// encryption_at_rest block. The key provider is derived from cloud so that
// users never have to restate AWS/GCP. A nil result means the field is left out
// of the request entirely, which is how encryption at rest is opted out of.
//
// Omitting the block selects a ScyllaDB-managed key, matching the desired default.
// Opting out takes an explicit "enabled = false".
func expandEncryptionAtRest(cloud string, raw interface{}) (*model.EncryptionAtRest, error) {
	block, configured := castToNestedBlock(raw)

	if configured {
		if enabled, _ := block["enabled"].(bool); !enabled {
			return nil, nil
		}
	}

	providers, ok := encryptionKeyProviders[strings.ToLower(cloud)]
	if !ok {
		if !configured {
			// The default must never fail a create for a cloud the user did
			// not ask to encrypt on.
			return nil, nil
		}
		return nil, fmt.Errorf("encryption at rest is not supported for cloud %q", cloud)
	}

	// key_id is Optional+Computed, but reading it off the diff is safe here:
	// create only ever runs against a null prior state - Terraform re-plans a
	// replacement with a null prior - so this is the configured key or nothing,
	// never a read of an outdated one.
	if keyID, _ := block["key_id"].(string); keyID != "" {
		return &model.EncryptionAtRest{Provider: providers.customerManaged, KeyID: keyID}, nil
	}

	return &model.EncryptionAtRest{Provider: providers.scyllaManaged}, nil
}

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

// flattenEncryptionAtRest always returns exactly one block, never an empty
// list. An unencrypted cluster reads back as "encryption_at_rest { enabled = false }".
// Returning an empty list would leave diffing against nothing forever.
func flattenEncryptionAtRest(raw *model.EncryptionAtRest) []map[string]interface{} {
	if raw == nil || raw.Provider == "" {
		return []map[string]interface{}{{
			"enabled":  false,
			"key_id":   "",
			"provider": "",
		}}
	}

	return []map[string]interface{}{{
		"enabled":  true,
		"key_id":   raw.KeyID,
		"provider": raw.Provider,
	}}
}

func isScalingEqual(lhs, rhs *model.Scaling) bool {
	if lhs == nil || !lhs.Enabled() {
		lhs = nil
	}
	if rhs == nil || !rhs.Enabled() {
		rhs = nil
	}

	if lhs == nil || rhs == nil {
		return lhs == rhs
	}

	if lhs.Mode != rhs.Mode {
		return false
	}
	if !slices.Equal(lhs.InstanceFamilies, rhs.InstanceFamilies) {
		return false
	}
	if !slices.Equal(lhs.InstanceTypeIDs, rhs.InstanceTypeIDs) {
		return false
	}

	return isScalingPoliciesEqual(lhs.Policies, rhs.Policies)
}

func isScalingPoliciesEqual(lhs, rhs *model.ScalingPolicies) bool {
	if lhs == nil || rhs == nil {
		return lhs == rhs
	}
	if !isScalingStoragePolicyEqual(lhs.Storage, rhs.Storage) {
		return false
	}
	if !isScalingVCPUPolicyEqual(lhs.VCPU, rhs.VCPU) {
		return false
	}
	return true
}

func isScalingStoragePolicyEqual(lhs, rhs *model.ScalingStoragePolicy) bool {
	if lhs == nil || rhs == nil {
		return lhs == rhs
	}
	return lhs.Min == rhs.Min && lhs.TargetUtilization == rhs.TargetUtilization
}

func isScalingVCPUPolicyEqual(lhs, rhs *model.ScalingVCPUPolicy) bool {
	if lhs == nil || rhs == nil {
		return lhs == rhs
	}
	return lhs.Min == rhs.Min
}

func hasScaling(cluster *model.Cluster) bool {
	if cluster == nil {
		return false
	}

	if cluster.Datacenter != nil && cluster.Datacenter.Scaling != nil && cluster.Datacenter.Scaling.Enabled() {
		return true
	}

	if len(cluster.Datacenters) == 1 {
		for _, dc := range cluster.Datacenters {
			if dc.Scaling != nil && dc.Scaling.Enabled() {
				return true
			}
		}
	}

	return false
}

func validateScaling(hasMinNodes, hasNodeType bool, scaling map[string]interface{}) error {
	if scaling != nil {
		hasInstanceFamilies := isNonEmptyList(scaling["instance_families"])
		hasInstanceTypes := isNonEmptyList(scaling["instance_types"])

		if hasInstanceFamilies == hasInstanceTypes {
			return fmt.Errorf(`exactly one of "instance_families" or "instance_types" must be configured in the "scaling" block`)
		}

		return nil
	}

	if !hasMinNodes && !hasNodeType {
		return fmt.Errorf(`either configure the "scaling" block or set both "min_nodes" and "node_type"`)
	}
	if !hasMinNodes {
		return fmt.Errorf(`"min_nodes" is required when the "scaling" block is not configured`)
	}
	if !hasNodeType {
		return fmt.Errorf(`"node_type" is required when the "scaling" block is not configured`)
	}

	return nil
}

// encryptionKeyIDRegexp mirrors the pattern the backend router enforces on
// customer-managed key IDs.
var encryptionKeyIDRegexp = regexp.MustCompile(`^key-[a-zA-Z0-9]+$`)

// validateEncryptionAtRest checks the configured encryption_at_rest block.
//
// keyID must come from the raw configuration rather than from the diff because
// the diff falls back to the key ID reported by the API.
func validateEncryptionAtRest(cloud string, enabled bool, keyID string) error {
	if !enabled {
		if keyID != "" {
			return fmt.Errorf(`"key_id" cannot be set when "enabled" is false in the "encryption_at_rest" block`)
		}
		return nil
	}

	if keyID != "" && !encryptionKeyIDRegexp.MatchString(keyID) {
		return fmt.Errorf(`invalid "key_id" %q in the "encryption_at_rest" block, expected a portal key ID such as "key-deadbeef"`, keyID)
	}

	if _, ok := encryptionKeyProviders[strings.ToLower(cloud)]; !ok {
		return fmt.Errorf("encryption at rest is not supported for cloud %q", cloud)
	}

	return nil
}

// validateEncryptionKeyIDNotRemoved reports dropping a customer-managed
// "key_id" from the configuration as an error.
//
// "key_id" is Optional+Computed so that the key ID the API returns can be read
// back into state, and the SDK suppresses the diff when an Optional+Computed
// value disappears from the configuration. Encryption at rest is also
// create-time only, so the removal can neither be applied in place nor planned
// as a replacement. Reporting it avoids confusion compared to silently ignoring it.
func validateEncryptionKeyIDNotRemoved(d *schema.ResourceDiff) error {
	if d.Id() == "" {
		return nil
	}

	configuredKeyID, blockConfigured := configuredEncryptionAtRest(d.GetRawConfig())
	if !blockConfigured || configuredKeyID != "" {
		// Dropping the whole block is the documented Optional+Computed no-op,
		// the same as for every other read back attribute on this resource.
		return nil
	}

	// The key provider is Computed, so the diff reports it as unknown as soon
	// as the block appears in the configuration. Only the prior state says
	// which key the cluster actually uses.
	state, _ := d.GetChange("encryption_at_rest")
	block, ok := castToNestedBlock(state)
	if !ok {
		return nil
	}

	keyID, _ := block["key_id"].(string)
	provider, _ := block["provider"].(string)
	if keyID == "" || !isCustomerManagedKeyProvider(provider) {
		return nil
	}

	return fmt.Errorf(
		`"key_id" is missing from the "encryption_at_rest" block but the cluster uses customer-managed key %q; `+
			`encryption at rest cannot be changed after creation, so either restore "key_id" or recreate the cluster`,
		keyID,
	)
}

// configuredEncryptionAtRest returns encryption_at_rest[0].key_id from the raw configuration.
// It also reports whether the block is configured at all.
func configuredEncryptionAtRest(config cty.Value) (keyID string, configured bool) {
	if config.IsNull() || !config.IsKnown() {
		// Destroy plan condition.
		return "", false
	}

	blocks := config.GetAttr("encryption_at_rest")
	if blocks.IsNull() || !blocks.IsKnown() || blocks.LengthInt() == 0 {
		return "", false
	}

	value := blocks.Index(cty.NumberIntVal(0)).GetAttr("key_id")
	if value.IsNull() || !value.IsKnown() {
		return "", true
	}

	return value.AsString(), true
}

func resourceClusterCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	scaling, _ := castToNestedBlock(d.Get("scaling"))
	_, hasMinNodes := d.GetOk("min_nodes")
	_, hasNodeType := d.GetOk("node_type")

	if err := validateScaling(hasMinNodes, hasNodeType, scaling); err != nil {
		return err
	}

	if err := validateConfiguredMinNodes(d); err != nil {
		return err
	}

	if err := validateConfiguredAvailabilityZones(d); err != nil {
		return err
	}

	if encryptionAtRest, ok := castToNestedBlock(d.Get("encryption_at_rest")); ok {
		enabled, _ := encryptionAtRest["enabled"].(bool)
		configuredKeyID, _ := configuredEncryptionAtRest(d.GetRawConfig())
		if err := validateEncryptionAtRest(d.Get("cloud").(string), enabled, configuredKeyID); err != nil {
			return err
		}
	}

	if err := validateEncryptionKeyIDNotRemoved(d); err != nil {
		return err
	}

	if err := validateAlternatorWriteIsolation(d); err != nil {
		return err
	}

	if err := planReplicationFactorChange(d); err != nil {
		return err
	}

	// The checks above need no API call, so they come first.
	c, _ := meta.(*scylla.Client)
	return checkCloudData(ctx, d, c)
}

// planReplicationFactorChange makes a change of replication_factor replace the
// cluster, because the API can set it only at creation.
//
// State written before the attribute existed has no value, and 0 is not a
// valid replication factor. A config value against such a state is not a
// change: the plan must not replace a cluster whose real value it does not
// know. The diff is cleared, and the next refresh writes the real value. If the
// real value is different from the config, that plan replaces the cluster.
func planReplicationFactorChange(d *schema.ResourceDiff) error {
	if d.Id() == "" || !d.HasChange("replication_factor") {
		return nil
	}

	if old, _ := d.GetChange("replication_factor"); old.(int) == 0 {
		return d.Clear("replication_factor")
	}

	return d.ForceNew("replication_factor")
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
									"The cluster will not scale below this threshold. If omitted, ScyllaDB Cloud manages baseline storage dynamically.",
								Required: true,
								Type:     schema.TypeInt,
							},
							"target_utilization": {
								Description: "Target storage utilization as a fraction between 0 and 1 (e.g. 0.75 = 75%). " +
									"The autoscaler adds or removes capacity to maintain this level. Defaults to 0.8. Maximum is 0.9. " +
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
									"If omitted, ScyllaDB Cloud manages compute capacity dynamically.",
								Required: true,
								Type:     schema.TypeInt,
							},
						}},
					},
				}},
			},
			"node_dns_names": {
				Description: "The cluster nodes DNS names.",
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

	clusterID, diags := parseClusterID(d)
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
		return diag.Errorf("failed to list cluster requests for cluster %d: %s", clusterID, err)
	case len(reqs) != 1:
		return diag.Errorf("unexpected number of cluster requests; expected 1, got %d: %+v", len(reqs), reqs)
	}
	if err := schemautils.Set(d, "request_id", reqs[0].ID); err != nil {
		return diag.FromErr(err)
	}

	if !reqs[0].Completed() {
		r, err := scyllaClient.WaitClusterRequestEnd(ctx, reqs[0].ID)
		switch {
		case stopIfDeleted(d, nil, err):
			return nil
		case err != nil:
			return diag.Errorf("failed to wait for cluster request %d: %s", reqs[0].ID, err)
		}
		if r.Failed() {
			return failedCreateDiags(ctx, scyllaClient, d, r)
		}
		if err := r.Err(); err != nil {
			return diag.Errorf("create of cluster %d did not complete: %s", clusterID, err)
		}
	}

	cluster, err := scyllaClient.GetCluster(ctx, clusterID)
	switch {
	case stopIfDeleted(d, cluster, err):
		return nil
	case err != nil:
		return diag.Errorf("failed to read cluster %d: %s", clusterID, err)
	}

	p := scyllaClient.Meta.ProviderByID(cluster.CloudProviderID)
	if p == nil {
		return diag.Errorf("unexpected cloud provider %d for cluster %d", cluster.CloudProviderID, cluster.ID)
	}

	if n := len(cluster.Datacenters); n != 1 {
		return diag.Errorf("clusters without datacenter or multi-datacenter clusters are not currently supported (found %d datacenters)", n)
	}

	instances, err := scyllaClient.ListCloudProviderInstancesPerRegion(ctx, cluster.CloudProviderID, cluster.Region.ID)
	if err != nil {
		return diag.Errorf("failed to list cloud provider instances for region %q: %s", cluster.Region.ExternalID, err)
	}

	instance, err := standardInstance(cluster, instances, p)
	if err != nil {
		return diag.FromErr(err)
	}

	// Without the instance, the read keeps node_type from the state, and the
	// state of an import has none.
	if instance == nil && !hasScaling(cluster) && d.Get("node_type").(string) == "" {
		return noActiveNodeDiag(cluster.ID)
	}

	caCert, warns := fetchCACertificate(ctx, scyllaClient, clusterID, d.Get("ca_certificate").(string))
	err = setClusterKVs(d, cluster, p.CloudProvider.Name, instance, caCert, instances, p)
	if err != nil {
		return diag.Errorf("failed to set cluster values for cluster %d: %s", cluster.ID, err)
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
	return diag.Errorf("cluster %d has no ACTIVE node, so its node_type is unknown: try again when it has ACTIVE nodes", clusterID)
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
		return nil, fmt.Errorf("unexpected instance ID for cluster %d: %d", cluster.ID, cluster.Datacenter.InstanceID)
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

func resourceClusterUpdate(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	// The update reads the cluster at the end, which writes the real value to
	// the state. So the check must come first.
	warns := replicationFactorUnknownWarning(d)

	scyllaClient := meta.(*scylla.Client)
	applied := false
	for i, step := range clusterUpdateSteps {
		if !d.HasChanges(step.fields...) {
			continue
		}
		applied = true
		diags := step.apply(ctx, d, scyllaClient)
		warns = append(warns, diags...)
		if d.Id() == "" {
			return warns // cluster was deleted
		}
		if diags.HasError() {
			return append(warns, keepOldValues(d, clusterUpdateSteps[i+1:])...)
		}
	}

	// When no step ran, the update did not call the API, so it does not read
	// the cluster. For example, backup_retention_days changes only in the
	// state, and the delete reads it from there.
	if !applied {
		return warns
	}
	return append(warns, resourceClusterRead(ctx, d, meta)...)
}

// clusterUpdateStep sends a change of fields to the API. The SDK stores the
// planned values of a failed update. The next read sets most fields from the
// API, but it keeps some from the state, such as min_nodes. Delete and a plan
// with -refresh=false also use the state, and delete sends the name. If apply
// fails before the cloud changes, apply must set such a field, and name, back
// to its old value. The update does this only for the fields of the steps
// that did not run.
type clusterUpdateStep struct {
	fields []string
	apply  func(ctx context.Context, d *schema.ResourceData, c *scylla.Client) diag.Diagnostics
}

// clusterUpdateSteps are the steps of an update, in the order in which the
// update applies them. A step that sends a cluster request waits for its end,
// because the API refuses a cluster request while another one is in progress.
var clusterUpdateSteps = []clusterUpdateStep{
	{fields: []string{"name"}, apply: updateName},
	{fields: []string{"min_nodes"}, apply: updateMinNodes},
	{fields: []string{"scaling"}, apply: updateScaling},
}

// keepOldValues keeps the old value of each changed field of steps that did
// not run. The SDK stores the planned values of a failed update. Without
// this, the next plan would not send a change of a field that the read keeps
// from the state, such as min_nodes.
func keepOldValues(d *schema.ResourceData, steps []clusterUpdateStep) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, step := range steps {
		for _, field := range step.fields {
			if old, _ := d.GetChange(field); d.HasChange(field) {
				diags = append(diags, diag.FromErr(schemautils.Set(d, field, old))...)
			}
		}
	}
	return diags
}

// replicationFactorUnknownWarning warns that the plan did not compare the
// configured replication_factor with the cluster. State written before the
// attribute existed has no value until the next refresh, and
// planReplicationFactorChange clears the diff in that case.
func replicationFactorUnknownWarning(d *schema.ResourceData) diag.Diagnostics {
	if old, _ := d.GetChange("replication_factor"); old.(int) != 0 {
		return nil
	}
	config := d.GetRawConfig()
	if config.IsNull() || config.GetAttr("replication_factor").IsNull() {
		return nil
	}
	return diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  fmt.Sprintf("Replication factor of cluster %s was not checked", d.Id()),
		Detail: "The state has no replication_factor, so the plan did not compare the " +
			"configured value with the cluster. Run terraform refresh or a plan without " +
			"-refresh=false. If the value of the cluster is different, that plan replaces the cluster.",
	}}
}

// updateName renames the cluster. The API refuses to rename a cluster that is
// not ACTIVE.
//
// When the API surely did not rename the cluster, for example because the name
// is already used, the state keeps the old name. When the API may have
// accepted the rename, for example after a general error, a 5xx answer or a
// failed wait for the request, the rename can still complete, so
// the state gets the new name, as for a resize. The next refresh reads the
// real name.
func updateName(ctx context.Context, d *schema.ResourceData, c *scylla.Client) diag.Diagnostics {
	oldName, newName := d.GetChange("name")
	keepName := func(diags diag.Diagnostics) diag.Diagnostics {
		return append(diags, diag.FromErr(schemautils.Set(d, "name", oldName))...)
	}

	clusterID, diags := parseClusterID(d)
	if diags != nil {
		return keepName(diags)
	}

	r, err := c.RenameCluster(ctx, clusterID, newName.(string))
	if err != nil {
		if scylla.IsClusterDeletedErr(err) {
			d.SetId("")
			return nil
		}
		failed := diag.Errorf("failed to rename cluster %d to %q: %s", clusterID, newName, err)
		if scylla.MayHaveRun(err) && !scylla.IsRenameRefusedErr(err) {
			return failed
		}
		return keepName(failed)
	}

	end, err := c.WaitClusterRequestEnd(ctx, r.ID)
	if err != nil {
		return diag.Errorf("failed waiting for the rename request %d of cluster %d: %s", r.ID, clusterID, err)
	}
	if err := end.Err(); err != nil {
		return keepName(diag.Errorf("failed to rename cluster %d to %q: %s", clusterID, newName, err))
	}
	return nil
}

func updateMinNodes(ctx context.Context, d *schema.ResourceData, scyllaClient *scylla.Client) diag.Diagnostics {
	// There are three scenarios:
	// - scale-out: newMinNodes > oldMinNodes
	// - scale-in: newMinNodes < oldMinNodes
	// - no-op: newMinNodes == oldMinNodes
	//
	// The update runs this step only when min_nodes changed.
	//
	// Scale-out is easy: we just request more nodes.
	//
	// Scale-in is more complicated. It may happen that it's currently
	// not possible, because after the scale-in there would be not enough
	// disk space. Such an update should fail, meaning that the value
	// of min_nodes should not be changed. A user can try again later.
	//
	// Note that it's not possible to update min_nodes and defer
	// scale-in until later, e.g., when there is enough disk space,
	// because min_nodes controls the resize API behavior rather
	// than controlling the desired state. If such a behavior is needed,
	// please consider X Cloud. More:
	// https://www.scylladb.com/product/scylladb-xcloud/

	oldMinNodesI, newMinNodesI := d.GetChange("min_nodes")
	oldMinNodes, newMinNodes := oldMinNodesI.(int), newMinNodesI.(int)

	// While the update checks whether to resize, a failure changes nothing in
	// the cloud, so keepMinNodes keeps min_nodes from the state. It does the
	// same for a resize request that ended and did not complete. The SDK
	// stores the planned values of a failed update, and the read keeps a
	// min_nodes below the node count, so a failed scale-in would never be
	// planned again. The planned values of fields outside the update steps
	// are stored as usual: for example, backup_retention_days changes only in
	// the state, and the delete reads it from there.
	keepMinNodes := func(diags diag.Diagnostics) diag.Diagnostics {
		return append(diags, diag.FromErr(schemautils.Set(d, "min_nodes", oldMinNodes))...)
	}

	clusterID, diags := parseClusterID(d)
	if diags != nil {
		return keepMinNodes(diags)
	}

	tflog.Debug(ctx, "Updating cluster min_nodes", map[string]interface{}{
		"cluster_id": clusterID,
		"old":        oldMinNodes,
		"new":        newMinNodes,
	})

	cluster, err := scyllaClient.GetCluster(ctx, clusterID)
	if err != nil {
		if scylla.IsClusterDeletedErr(err) {
			d.SetId("")
			return nil // cluster was deleted
		}
		return keepMinNodes(diag.Errorf("failed to get the cluster with ID %d: %s", clusterID, err))
	}

	if n := len(cluster.Datacenters); n != 1 {
		return keepMinNodes(diag.Errorf("clusters without datacenter or multi-datacenter clusters are not currently supported (found %d datacenters)", n))
	}

	// Resize will fail if there is any ongoing cluster request.
	if err := scyllaClient.AwaitNoInProgressRequests(ctx, cluster.ID); err != nil {
		return keepMinNodes(diag.Errorf("failed waiting for no in-progress cluster requests for cluster %d: %s", cluster.ID, err))
	}

	// Re-fetch the cluster to get the current node count after waiting,
	// as it may have changed during the wait period.
	cluster, err = scyllaClient.GetCluster(ctx, clusterID)
	if err != nil {
		if scylla.IsClusterDeletedErr(err) {
			d.SetId("")
			return nil // cluster was deleted
		}
		return keepMinNodes(diag.Errorf("failed to get the cluster with ID %d: %s", clusterID, err))
	}

	// The read keeps min_nodes from the state while the datacenter has no
	// ACTIVE node, but the resize needs the instance, and the API reports
	// instance ID 0 then.
	if cluster.Datacenter.InstanceID == 0 {
		return keepMinNodes(noActiveNodeDiag(cluster.ID))
	}

	curNodesCount := len(model.NodesByStatus(cluster.Nodes, "ACTIVE"))

	if newMinNodes == curNodesCount {
		tflog.Debug(ctx, "Current number of nodes equals min_nodes; return", map[string]interface{}{
			"cluster_id":      clusterID,
			"cur_nodes_count": curNodesCount,
			"new_min_nodes":   newMinNodes,
		})
		return nil
	}

	// The API opens a support ticket for each resize that it sends to
	// support. While one waits for support, the update does not send it
	// again. A resize to another size goes through, because the user cannot
	// close the request that waits.
	pending, err := supportResize(ctx, scyllaClient, cluster.ID, cluster.Datacenter.ID, newMinNodes)
	if err != nil {
		return keepMinNodes(diag.Errorf("failed to list the resize requests of cluster %d: %s", cluster.ID, err))
	}
	if pending != nil {
		return keepMinNodes(supportResizeDiag(cluster.ID, *pending, oldMinNodes))
	}

	tflog.Debug(ctx, "min_nodes is different than current number of nodes; proceed with resize", map[string]interface{}{
		"cluster_id":      clusterID,
		"cur_nodes_count": curNodesCount,
		"new_min_nodes":   newMinNodes,
	})

	// The API can save the resize request and still answer with an error.
	// So if the resize call or the wait fails, the update stores the planned
	// min_nodes, as before. Keeping the old value would plan the resize
	// again and could send it twice.
	resizeRequest, err := scyllaClient.ResizeCluster(
		ctx,
		cluster.ID,
		cluster.Datacenter.ID,
		cluster.Datacenter.InstanceID,
		newMinNodes,
	)
	if err != nil {
		return diag.Errorf("error resizing cluster: %s", err)
	}

	r, err := scyllaClient.WaitClusterRequestEnd(ctx, resizeRequest.ID)
	if err != nil {
		return diag.Errorf(
			"failed waiting for the cluster resize with ID %d for the cluster %d: %s",
			resizeRequest.ID, cluster.ID, err,
		)
	}

	if r.Completed() {
		return nil
	}
	return keepMinNodes(resizeEndedDiag(cluster.ID, r, oldMinNodes, newMinNodes))
}

// resizeEndedDiag is the error for a resize request r that ended and did not
// complete.
func resizeEndedDiag(clusterID int64, r model.ClusterRequest, oldMinNodes, newMinNodes int) diag.Diagnostics {
	if r.NotAutomated() {
		return supportResizeDiag(clusterID, r, oldMinNodes)
	}
	detail := fmt.Sprintf("The state keeps min_nodes = %d. Until the cluster has %d nodes, each apply sends the resize again.",
		oldMinNodes, newMinNodes)
	if r.ProgressDescription != "" {
		detail = "The API reports: " + r.ProgressDescription + "\n\n" + detail
	}
	return diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  fmt.Sprintf("Resize request %d of cluster %d ended with status %s", r.ID, clusterID, r.Status),
		Detail:   detail,
	}}
}

// supportResize returns the newest resize request of the cluster if the API
// sent it to support and it resizes datacenter dcID to nodes nodes, else nil.
func supportResize(ctx context.Context, c *scylla.Client, clusterID, dcID int64, nodes int) (*model.ClusterRequest, error) {
	reqs, err := c.ListClusterRequest(ctx, clusterID, scylla.ListClusterRequestParams{Type: "RESIZE_CLUSTER_V3"})
	if err != nil || len(reqs) == 0 {
		return nil, err
	}
	r := slices.MaxFunc(reqs, func(a, b model.ClusterRequest) int { return cmp.Compare(a.ID, b.ID) })
	if !r.NotAutomated() || r.TargetNodes(dcID) != nodes {
		return nil, nil
	}
	return &r, nil
}

// supportResizeDiag is the error for a resize request r that the API sent to
// support instead of doing it.
func supportResizeDiag(clusterID int64, r model.ClusterRequest, oldMinNodes int) diag.Diagnostics {
	detail := "The API did not resize the cluster (status NOT_AUTOMATED)."
	if reason := r.ManualProcessingReason(); reason != "" {
		detail += fmt.Sprintf(" Self-service does not allow this resize (%s).", reason)
	}
	detail += fmt.Sprintf(" Contact ScyllaDB Cloud support about request %d.\n\n"+
		"The state keeps min_nodes = %d. While request %d waits for support, the provider does not send this resize again. "+
		"To send it again, ask support to close or cancel request %d, then run apply.",
		r.ID, oldMinNodes, r.ID, r.ID)
	return diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  fmt.Sprintf("The API sent resize request %d of cluster %d to ScyllaDB Cloud support", r.ID, clusterID),
		Detail:   detail,
	}}
}

func updateScaling(ctx context.Context, d *schema.ResourceData, scyllaClient *scylla.Client) diag.Diagnostics {
	clusterID, diags := parseClusterID(d)
	if diags != nil {
		return diags
	}

	cluster, err := scyllaClient.GetCluster(ctx, clusterID)
	if err != nil {
		if scylla.IsClusterDeletedErr(err) {
			d.SetId("")
			return nil
		}
		return diag.Errorf("failed to get the cluster with ID %d: %s", clusterID, err)
	}

	if n := len(cluster.Datacenters); n != 1 {
		return diag.Errorf("clusters without datacenter or multi-datacenter clusters are not currently supported (found %d datacenters)", n)
	}

	instances, err := scyllaClient.ListCloudProviderInstancesPerRegion(ctx, cluster.CloudProviderID, cluster.Region.ID)
	if err != nil {
		return diag.Errorf("failed to list cloud provider instances: %s", err)
	}

	cloudProvider := scyllaClient.Meta.ProviderByID(cluster.CloudProviderID)
	if cloudProvider == nil {
		return diag.Errorf("unexpected cloud provider %d for cluster %d", cluster.CloudProviderID, cluster.ID)
	}

	desiredScaling, err := expandScaling(d.Get("scaling"), cluster.Region.ExternalID, instances, cloudProvider)
	if err != nil {
		return diag.FromErr(err)
	}
	if desiredScaling == nil {
		return diag.Errorf("scaling block must be configured for scaling updates")
	}
	remoteScaling := cluster.Datacenters[0].Scaling

	if !hasScaling(cluster) {
		return diag.Errorf("scaling updates are supported only for X Cloud clusters")
	}

	if isScalingEqual(desiredScaling, remoteScaling) {
		return nil
	}

	request, err := scyllaClient.UpdateDcScalingPolicy(ctx, cluster.ID, cluster.Datacenter.ID, desiredScaling)
	if err != nil {
		var apiErr *scylla.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "041008" {
			return diag.Errorf("X-Cloud clusters do not support manual resizing. Use the scaling block to adjust capacity policies.")
		}
		return diag.Errorf("failed to update cluster scaling: %s", err)
	}

	if request == nil || request.ID == 0 {
		return diag.Errorf("failed to update cluster scaling: missing cluster request ID in response")
	}

	if err := scyllaClient.AwaitClusterRequest(ctx, request.ID); err != nil {
		return diag.Errorf("failed waiting for scaling update request %d for cluster %d: %s", request.ID, cluster.ID, err)
	}

	return nil
}

func resourceClusterDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	c := meta.(*scylla.Client)

	clusterID, diags := parseClusterID(d)
	if diags != nil {
		return diags
	}

	name, ok := d.GetOk("name")
	if !ok {
		return diag.Errorf("failed to read the cluster name from the resource")
	}

	backupRetentionDays := d.Get("backup_retention_days").(int)

	if err := c.DeleteClusterAndWait(ctx, clusterID, name.(string), backupRetentionDays); err != nil {
		return diag.Errorf("failed to delete the cluster: %s", err)
	}

	return nil
}

func parseClusterID(d *schema.ResourceData) (int64, diag.Diagnostics) {
	clusterID, err := strconv.ParseInt(d.Id(), 10, 64)
	if err != nil {
		return 0, diag.Errorf("failed to parse a cluster ID %q: %s", d.Id(), err)
	}
	return clusterID, nil
}

// validateAvailabilityZoneIDs validates that the provided AZ IDs are valid for
// the given region. The upper limit is the replication factor, which the plan
// checks in validateConfiguredAvailabilityZones.
func validateAvailabilityZoneIDs(ctx context.Context, c *scylla.Client, cloudAccountID, regionID int64, azIDs []string) error {
	if len(azIDs) < 1 {
		return errors.New("at least 1 availability zone ID is required")
	}

	// Check for duplicate AZ IDs.
	seen := make(map[string]struct{}, len(azIDs))
	var duplicates []string
	for _, azID := range azIDs {
		if _, ok := seen[azID]; ok {
			duplicates = append(duplicates, azID)
		} else {
			seen[azID] = struct{}{}
		}
	}
	if len(duplicates) > 0 {
		return fmt.Errorf("duplicate availability zone IDs are not allowed: %v", duplicates)
	}

	// Validate available AZ IDs.
	availableAZs, err := c.ListAvailabilityZoneIDs(ctx, cloudAccountID, regionID)
	if err != nil {
		return fmt.Errorf("failed to list availability zones for region: %w", err)
	}

	availableSet := make(map[string]struct{}, len(availableAZs))
	for _, az := range availableAZs {
		availableSet[az] = struct{}{}
	}

	var invalidAZs []string
	for _, azID := range azIDs {
		if _, ok := availableSet[azID]; !ok {
			invalidAZs = append(invalidAZs, azID)
		}
	}

	if len(invalidAZs) > 0 {
		return fmt.Errorf(
			"invalid availability zone IDs %v; available AZ IDs for this region are: %v",
			invalidAZs,
			availableAZs,
		)
	}

	return nil
}
