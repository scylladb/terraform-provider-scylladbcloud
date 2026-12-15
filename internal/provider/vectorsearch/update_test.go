package vectorsearch

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateVectorSearchFields(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_vector_search", ResourceVectorSearch(), providertest.Fixture{
		Name:   "aws",
		Config: vectorSearchConfig(),
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv, c := start(t)
			srv.Reply(http.MethodGet, vectorSearchPath, nodes(2, smallID))
			return c, srv, vectorSearchState()
		},
		Values: map[string][2]any{
			"node_type": {largeType, "r7g.2xlarge"},
		},
	})
}
