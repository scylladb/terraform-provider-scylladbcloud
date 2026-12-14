package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// clusterConfig is the configuration of a cluster: ResourceData in the
// create, ResourceDiff in the plan.
type clusterConfig interface {
	Get(key string) any
	GetOk(key string) (any, bool)
	GetRawConfig() cty.Value
}

// checkCloudData checks the cloud data of a new cluster at plan. For a
// replacement, Terraform plans the new cluster as a create, so the check
// also runs for it. An in-place update must work also when a value, such as
// scylla_version, is no longer offered for new clusters. Unit tests that plan
// without a client get no check.
func checkCloudData(ctx context.Context, d *schema.ResourceDiff, c *scylla.Client) error {
	config := d.GetRawConfig()
	if c == nil || config.IsNull() || !config.IsKnown() || d.Id() != "" {
		return nil
	}
	_, err := resolveCloudData(ctx, c, d)
	return err
}

// cloudData is the cloud data that a cluster configuration selects.
type cloudData struct {
	provider  *scylla.CloudProvider
	region    *model.CloudProviderRegion
	instances []model.CloudProviderInstance
	instance  *model.CloudProviderInstance // node_type, nil with scaling
	scaling   *model.Scaling
	versionID int64
	zones     []string
}

// resolveCloudData finds the cloud data of the cluster configuration d in
// the deployment metadata and the API. It fails for a value that ScyllaDB
// Cloud does not have. At plan, it does not check a value that the plan does
// not know, or a value whose check needs it. The result is then partial.
func resolveCloudData(ctx context.Context, c *scylla.Client, d clusterConfig) (*cloudData, error) {
	var (
		cd     = &cloudData{versionID: c.Meta.ScyllaVersions.DefaultScyllaVersionID}
		config = d.GetRawConfig()
		err    error
	)
	known := func(name string) bool {
		return config.IsNull() || config.GetAttr(name).IsWhollyKnown()
	}

	// The create uses the default version for an empty scylla_version.
	if version, ok := d.GetOk("scylla_version"); ok && known("scylla_version") {
		v, err := lookupVersion(c.Meta, version.(string))
		if err != nil {
			return nil, err
		}
		cd.versionID = v.ID
	}

	if !known("cloud") || !known("region") {
		return cd, nil
	}
	if cd.provider, err = lookupCloud(c.Meta, d.Get("cloud").(string)); err != nil {
		return nil, err
	}
	region := d.Get("region").(string)
	if cd.region, err = lookupRegion(cd.provider, region); err != nil {
		return nil, err
	}
	cd.instances, err = c.ListCloudProviderInstancesPerRegion(ctx, cd.provider.CloudProvider.ID, cd.region.ID)
	if err != nil {
		return nil, fmt.Errorf("cannot read the node types of region %s: %w", region, err)
	}

	if known("scaling") {
		if cd.scaling, err = expandScaling(d.Get("scaling"), region, cd.instances, cd.provider); err != nil {
			return nil, err
		}
		nodeType, nodeTypeOK := d.GetOk("node_type")
		diskSize, diskSizeOK := d.GetOk("node_disk_size")
		if !known("node_disk_size") {
			diskSize = 0
		}
		if cd.scaling == nil && known("node_type") {
			cd.instance, err = lookupNodeType(cd.provider, cd.instances, cd.region.ExternalID, nodeType.(string), diskSize.(int))
			if err != nil {
				return nil, err
			}
		} else if cd.scaling != nil && (nodeTypeOK || diskSizeOK) {
			return nil, diagerr.Config(errors.New(`"node_type" and "node_disk_size" are not supported when the "scaling" block is configured`))
		}
	}

	if zones, ok := d.GetOk("availability_zone_ids"); ok && known("availability_zone_ids") && known("byoa_id") {
		byoaID, _ := d.GetOk("byoa_id")
		accountID, err := cloudAccountID(ctx, c, cd.provider, int64(byoaID.(int)))
		if err != nil {
			return nil, err
		}
		cd.zones = sortedStrings(zones.(*schema.Set))
		if err := validateAvailabilityZoneIDs(ctx, c, accountID, cd.region.ID, cd.zones); err != nil {
			return nil, err
		}
	}

	return cd, nil
}

func lookupCloud(meta *scylla.Cloudmeta, cloud string) (*scylla.CloudProvider, error) {
	if p := meta.ProviderByName(cloud); p != nil {
		return p, nil
	}
	return nil, diagerr.Config(fmt.Errorf(`unrecognized value %q for "cloud" attribute`, cloud))
}

func lookupRegion(p *scylla.CloudProvider, region string) (*model.CloudProviderRegion, error) {
	if r := p.RegionByName(region); r != nil {
		return r, nil
	}
	return nil, diagerr.Config(fmt.Errorf(`unrecognized value %q for "region" attribute`, region))
}

// lookupNodeType finds the instance of a Standard cluster in the instances of
// region. A diskSize of 0 matches each disk size.
func lookupNodeType(p *scylla.CloudProvider, instances []model.CloudProviderInstance, region, nodeType string, diskSize int) (*model.CloudProviderInstance, error) {
	if diskSize != 0 {
		if i := p.InstanceByNameAndDiskSizeFromInstances(nodeType, diskSize, instances); i != nil {
			return i, nil
		}
		return nil, diagerr.Config(fmt.Errorf(
			`unrecognized value combination: %q for "node_type" and %d for "node_disk_size" attributes`,
			nodeType, diskSize,
		))
	}
	if i := p.InstanceByNameFromInstances(nodeType, instances); i != nil {
		return i, nil
	}
	return nil, diagerr.Config(fmt.Errorf(`unsupported node_type %q in region %s`, nodeType, region))
}

func lookupInstanceFamily(p *scylla.CloudProvider, instances []model.CloudProviderInstance, region, family string) error {
	if i := p.InstanceByFamilyNameFromInstances(family, instances); i != nil {
		return nil
	}
	return diagerr.Config(fmt.Errorf("unsupported scaling instance_family %q in region %s", family, region))
}

func lookupInstanceType(p *scylla.CloudProvider, instances []model.CloudProviderInstance, region, instanceType string) (*model.CloudProviderInstance, error) {
	if i := p.InstanceByNameFromInstances(instanceType, instances); i != nil {
		return i, nil
	}
	return nil, diagerr.Config(fmt.Errorf("unsupported scaling instance_type %q in region %s", instanceType, region))
}

func lookupVersion(meta *scylla.Cloudmeta, version string) (*model.ScyllaVersion, error) {
	if v := meta.VersionByName(version); v != nil {
		return v, nil
	}
	return nil, diagerr.Config(fmt.Errorf(`unrecognized value %q for "scylla_version" attribute`, version))
}

// cloudAccountID returns the cloud account that gets the cluster: the BYOA
// account byoaID, or the active account of ScyllaDB when byoaID is 0.
func cloudAccountID(ctx context.Context, c *scylla.Client, p *scylla.CloudProvider, byoaID int64) (int64, error) {
	if byoaID != 0 {
		return byoaID, nil
	}

	accounts, err := c.ListCloudAccounts(ctx)
	if err != nil {
		return 0, fmt.Errorf("cannot read the cloud accounts: %w", err)
	}

	ca := model.FindScyllaCloudAccount(accounts, p.CloudProvider.ID)
	if ca == nil {
		return 0, fmt.Errorf("ScyllaDB Cloud has no active cloud account of its own for %s", p.CloudProvider.Name)
	}
	return ca.ID, nil
}

func sortedStrings(s *schema.Set) []string {
	out := make([]string, 0, s.Len())
	for _, v := range s.List() {
		out = append(out, v.(string))
	}
	slices.Sort(out)
	return out
}

// validateAvailabilityZoneIDs validates that the provided AZ IDs are valid for
// the given region. The upper limit is the replication factor, which the plan
// checks in validateConfiguredAvailabilityZones.
func validateAvailabilityZoneIDs(ctx context.Context, c *scylla.Client, cloudAccountID, regionID int64, azIDs []string) error {
	if len(azIDs) < 1 {
		return diagerr.Config(errors.New("at least 1 availability zone ID is required"))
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
		return diagerr.Config(fmt.Errorf("duplicate availability zone IDs are not allowed: %v", duplicates))
	}

	// Validate available AZ IDs.
	availableAZs, err := c.ListAvailabilityZoneIDs(ctx, cloudAccountID, regionID)
	if err != nil {
		return fmt.Errorf("cannot read the availability zones of the region: %w", err)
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
		return diagerr.Config(fmt.Errorf(
			"invalid availability zone IDs %v; available AZ IDs for this region are: %v",
			invalidAZs,
			availableAZs,
		))
	}

	return nil
}
