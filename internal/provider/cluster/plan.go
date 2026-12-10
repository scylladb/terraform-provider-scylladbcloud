package cluster

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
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
