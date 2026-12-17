package cluster

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestReadClustersDataSource(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	serveClusterList(srv, 1,
		model.ClusterSummary{ID: 9, ClusterName: "prod-b", Status: "ACTIVE"},
		model.ClusterSummary{ID: 4, ClusterName: "prod-a", Status: "ACTIVE"},
		model.ClusterSummary{ID: 5, ClusterName: "prod-c", Status: "BOOTSTRAPPING"},
		model.ClusterSummary{ID: 6, ClusterName: "dev-prod", Status: "ACTIVE"},
	)
	d := schema.TestResourceDataRaw(t, DataSourceClusters().Schema, map[string]any{"name_regex": "^prod-", "status": "ACTIVE"})

	diags := dataSourceClustersRead(t.Context(), d, srv.Client(t))

	require.Equal(t, diag.Diagnostics{{
		Severity: diag.Warning,
		Summary:  "The API could not read 1 of the clusters of the account",
		Detail: "The list does not include these clusters, also if they match the filters. " +
			"Try again. If the warning continues, contact ScyllaDB Cloud support.",
	}}, diags)
	require.Equal(t, []any{
		map[string]any{"cluster_id": 4, "name": "prod-a", "status": "ACTIVE"},
		map[string]any{"cluster_id": 9, "name": "prod-b", "status": "ACTIVE"},
	}, d.Get("clusters"))
}
