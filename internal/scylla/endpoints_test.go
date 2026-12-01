package scylla_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestListClustersInstanceEnvironmentNumber(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	// A cluster with no ACTIVE node has a number in instance.environment.
	srv.Reply(http.MethodGet, "/account/1/clusters", json.RawMessage(`{"clusters":[
		{"id":60791,"clusterName":"tf-acc-test-basic-gcp-q9w8e7r6","status":"BOOTSTRAP_ERROR","instance":{"id":40,"environment":0}},
		{"id":60792,"clusterName":"production","status":"ACTIVE","instance":{"id":41,"environment":"PRODUCTION"}}
	]}`))

	clusters, err := srv.Client(t).ListClusters(context.Background())

	require.NoError(t, err)
	require.Len(t, clusters, 2)
	require.Equal(t, int64(60791), clusters[0].ID)
	require.Equal(t, "tf-acc-test-basic-gcp-q9w8e7r6", clusters[0].ClusterName)
}
