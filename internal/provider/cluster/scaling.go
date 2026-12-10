package cluster

import (
	"fmt"
	"slices"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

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
