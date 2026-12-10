package privateconn

import (
	"context"
	"fmt"
	"strings"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// ResolveDatacenter finds the datacenter of the cluster by name in any
// letter case, and checks that it runs on the cloud of k. The check is
// skipped when the API names no cloud provider.
func ResolveDatacenter(
	ctx context.Context,
	c *scylla.Client,
	k Kind,
	clusterID int64,
	name string,
) (model.Datacenter, error) {
	dcs, err := c.ListDataCenters(ctx, clusterID)
	if err != nil {
		return model.Datacenter{}, fmt.Errorf("cannot list the datacenters of cluster %d: %w", clusterID, err)
	}

	names := make([]string, 0, len(dcs))
	for _, dc := range dcs {
		names = append(names, dc.Name)
		if !strings.EqualFold(dc.Name, name) {
			continue
		}
		if p := dc.CloudProvider; p != nil && p.Name != "" && !strings.EqualFold(p.Name, k.Cloud) {
			return model.Datacenter{}, errE01c(k, name, clusterID, p.Name)
		}
		return dc, nil
	}

	return model.Datacenter{}, errE01(name, clusterID, names)
}

// DatacenterName returns the name of datacenter dcID. The list has ACTIVE
// datacenters only, so a datacenter that is not listed is not ready yet.
func DatacenterName(ctx context.Context, c *scylla.Client, clusterID, dcID int64) (string, error) {
	dcs, err := c.ListDataCenters(ctx, clusterID)
	if err != nil {
		return "", fmt.Errorf("cannot list the datacenters of cluster %d: %w", clusterID, err)
	}

	for _, dc := range dcs {
		if dc.ID == dcID {
			return dc.Name, nil
		}
	}

	return "", errDatacenterNotActive(clusterID, dcID)
}
