package cluster

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// A plan that replaces the cluster checks the cloud data as for a new
// cluster. A plan that only updates it does not.
func TestReplaceChecksCloudData(t *testing.T) {
	t.Parallel()
	const retired = "2019.1.0"
	for _, tt := range []struct {
		name    string
		change  map[string]any
		wantErr bool
	}{
		{name: "no replacement", change: map[string]any{"min_nodes": 6}},
		{name: "replication_factor replaces", change: map[string]any{"replication_factor": 1}, wantErr: true},
		{name: "node_type replaces", change: map[string]any{"node_type": scyllatest.LargeInstance}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			cl := scyllatest.Cluster(3)
			cl.ScyllaVersion = &model.ScyllaVersion{ID: 1, Version: retired}
			state := importCluster(t, srv, c, cl)

			config := standardConfig()
			config["scylla_version"] = retired
			for k, v := range tt.change {
				config[k] = v
			}
			_, err := providertest.Plan(t, ResourceCluster(), c, state, config)

			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, `unrecognized value "2019.1.0" for "scylla_version" attribute`)
		})
	}
}
