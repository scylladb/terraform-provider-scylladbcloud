package privateconn_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
)

func TestParseImportID(t *testing.T) {
	clusterID, connID, err := privateconn.ParseImportID("3/12")
	require.NoError(t, err)
	require.Equal(t, int64(3), clusterID)
	require.Equal(t, int64(12), connID)

	for _, id := range []string{"12", "a/12", "3/b", "3/12/DC", "0/12", "3/0", ""} {
		t.Run(id, func(t *testing.T) {
			_, _, err := privateconn.ParseImportID(id)
			require.EqualError(
				t,
				err,
				`import ID must be <cluster_id>/<connection_id>, for example 123/45; got "`+id+`"`,
			)
		})
	}
}
