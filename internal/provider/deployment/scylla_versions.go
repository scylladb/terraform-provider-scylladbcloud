package deployment

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func DataSourceScyllaVersions() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the ScyllaDB versions that a new cluster can run. " +
			"ScyllaDB Cloud can refuse some combinations of node type and ScyllaDB version when it creates the cluster.",
		ReadContext: dataSourceScyllaVersionsRead,
		Schema: map[string]*schema.Schema{
			"versions": {
				Description: "The ScyllaDB versions, the values for the `scylla_version` argument of `scylladbcloud_cluster` (e.g. 2025.1.0). " +
					"The list is not sorted by version number.",
				Type:     schema.TypeList,
				Computed: true,
				Elem:     &schema.Schema{Type: schema.TypeString},
			},
			"default_version": {
				Description: "The ScyllaDB version that a new cluster gets when `scylla_version` is not set. " +
					"Empty when ScyllaDB Cloud has no default version.",
				Type:     schema.TypeString,
				Computed: true,
			},
		},
	}
}

func dataSourceScyllaVersionsRead(_ context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	sv := meta.(*scylla.Client).Meta.ScyllaVersions

	var defaultVersion string
	versions := make([]string, 0, len(sv.ScyllaVersions))
	for _, v := range sv.ScyllaVersions {
		versions = append(versions, v.Version)
		if v.ID == sv.DefaultScyllaVersionID {
			defaultVersion = v.Version
		}
	}

	d.SetId("scylla_versions")
	s := schemautils.NewSetter(d)
	s.Set("versions", versions)
	s.Set("default_version", defaultVersion)
	return diagerr.Internal(s.Err())
}
