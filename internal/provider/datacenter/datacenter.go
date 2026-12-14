// Package datacenter finds the datacenter of a cluster that a resource
// configuration names.
package datacenter

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// Find returns the datacenter of dcs with the name name, in any letter case,
// or nil.
func Find(dcs []model.Datacenter, name string) *model.Datacenter {
	i := slices.IndexFunc(dcs, func(dc model.Datacenter) bool {
		return strings.EqualFold(dc.Name, name)
	})
	if i < 0 {
		return nil
	}
	return &dcs[i]
}

// Planned returns the datacenter that the attributes cluster_id and
// datacenter of d name. It returns nil and no error when the plan does not
// know cluster_id or datacenter, for example for a cluster that the apply
// creates, and when meta has no client, as in unit tests that plan without
// one. It returns an error when the cluster has no such datacenter.
func Planned(ctx context.Context, d *schema.ResourceDiff, meta any) (*model.Datacenter, error) {
	c, _ := meta.(*scylla.Client)
	config := d.GetRawConfig()
	if c == nil || config.IsNull() || !config.IsKnown() {
		return nil, nil
	}

	clusterIDVal, dcNameVal := config.GetAttr("cluster_id"), config.GetAttr("datacenter")
	if !clusterIDVal.IsKnown() || clusterIDVal.IsNull() || !dcNameVal.IsKnown() || dcNameVal.IsNull() {
		return nil, nil
	}
	clusterID, _ := clusterIDVal.AsBigFloat().Int64()
	return Lookup(ctx, c, clusterID, dcNameVal.AsString())
}

// Lookup returns the ACTIVE datacenter of cluster clusterID with the name
// name, in any letter case. When the cluster has no such datacenter, the
// error is a configuration error that names the datacenters of the cluster.
func Lookup(ctx context.Context, c *scylla.Client, clusterID int64, name string) (*model.Datacenter, error) {
	dcs, err := c.ListDataCenters(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("cannot read the datacenters of cluster %d: %w", clusterID, err)
	}

	if dc := Find(dcs, name); dc != nil {
		return dc, nil
	}
	names := make([]string, 0, len(dcs))
	for _, dc := range dcs {
		names = append(names, dc.Name)
	}
	return nil, diagerr.Config(fmt.Errorf("unknown datacenter %q for cluster %d, expected one of: %s", name, clusterID, strings.Join(names, ", ")))
}

// Check is a CustomizeDiff function. It checks that the cluster of a new
// resource has the configured datacenter, as Planned does. It does not check
// an existing resource: a change of cluster_id or datacenter must replace
// it, and Terraform then plans the new resource again as a create.
func Check(ctx context.Context, d *schema.ResourceDiff, meta any) error {
	if d.Id() != "" {
		return nil
	}
	_, err := Planned(ctx, d, meta)
	return err
}
