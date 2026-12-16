// Package deployment finds the values that a cluster can be deployed with:
// cloud providers, regions, node types, vector search node types, ScyllaDB
// versions and availability zones.
package deployment

import (
	"context"
	"fmt"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// LookupCloud finds the cloud provider with the name cloud, such as AWS, in
// the deployment metadata.
func LookupCloud(meta *scylla.Cloudmeta, cloud string) (*scylla.CloudProvider, error) {
	if p := meta.ProviderByName(cloud); p != nil {
		return p, nil
	}
	return nil, diagerr.Config(fmt.Errorf(`unrecognized value %q for "cloud" attribute`, cloud))
}

// LookupRegion finds the region with the name region, such as us-east-1, in
// the regions of the cloud provider p.
func LookupRegion(p *scylla.CloudProvider, region string) (*model.CloudProviderRegion, error) {
	if r := p.RegionByName(region); r != nil {
		return r, nil
	}
	return nil, diagerr.Config(fmt.Errorf(
		`unrecognized value %q for "region" attribute: the scylladbcloud_regions data source lists the regions of %s`,
		region, p.CloudProvider.Name,
	))
}

// LookupNodeType finds the first instance with the name nodeType, such as
// i8g.large, in instances, the instances of region.
func LookupNodeType(p *scylla.CloudProvider, instances []model.CloudProviderInstance, region, nodeType string) (*model.CloudProviderInstance, error) {
	if i := p.InstanceByNameFromInstances(nodeType, instances); i != nil {
		return i, nil
	}
	return nil, diagerr.Config(fmt.Errorf(`unsupported node_type %q in region %s`, nodeType, region))
}

// CloudAccountID returns the cloud account that gets the cluster: the BYOA
// account byoaID, or the active account of ScyllaDB when byoaID is 0.
func CloudAccountID(ctx context.Context, c *scylla.Client, p *scylla.CloudProvider, byoaID int64) (int64, error) {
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
