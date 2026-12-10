package diagerr

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func TestErrorf(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		err        error
		wantDetail string
	}{
		{
			name: "wrapped API error with a code",
			err:  fmt.Errorf("wait for request 4: %w", &scylla.APIError{Code: "044005", Message: "Cluster name is already used"}),
			wantDetail: "wait for request 4: API error 044005: Cluster name is already used\n\n" +
				"Correct the problem that the API error shows. Then try again. " +
				"If the error continues, contact ScyllaDB Cloud support and give them error code 044005.",
		},
		{
			name: "API error without a code",
			err:  &scylla.APIError{Message: "Not Found", StatusCode: 404},
			wantDetail: "API error: Not Found\n\n" +
				"Correct the problem that the API error shows. Then try again. " +
				"If the error continues, contact ScyllaDB Cloud support.",
		},
		{
			// The user cannot correct a gateway error.
			name:       "API error without a code from a gateway",
			err:        &scylla.APIError{Message: "Bad Gateway", StatusCode: 502},
			wantDetail: "API error: Bad Gateway\n\n" + Retry,
		},
		{
			name:       "time limit",
			err:        fmt.Errorf("wait for cluster 3: %w", context.DeadlineExceeded),
			wantDetail: "wait for cluster 3: context deadline exceeded\n\n" + timeout,
		},
		{
			name:       "configuration error",
			err:        fmt.Errorf("resolve region: %w", Config(errors.New(`unrecognized value "mars" for "region" attribute`))),
			wantDetail: "resolve region: unrecognized value \"mars\" for \"region\" attribute\n\n" + Configure,
		},
		{
			name:       "other error",
			err:        errors.New("connection reset by peer"),
			wantDetail: "connection reset by peer\n\n" + Retry,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, diag.Diagnostics{{
				Severity: diag.Error,
				Summary:  "Cannot read cluster 3",
				Detail:   tt.wantDetail,
			}}, Errorf(tt.err, "Cannot read cluster %d", 3))
		})
	}
}

func TestWithActionWithoutCause(t *testing.T) {
	t.Parallel()
	require.Equal(t, diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  "Cannot find datacenter \"dc2\"",
		Detail:   "Set datacenter to dc1.",
	}}, WithAction(nil, "Set datacenter to dc1.", "Cannot find datacenter %q", "dc2"))
}

func TestInternal(t *testing.T) {
	t.Parallel()
	require.Nil(t, Internal(nil))
	require.Equal(t, diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  "The provider has an internal error",
		Detail:   "cannot set \"name\" in the state\n\n" + Support,
	}}, Internal(errors.New(`cannot set "name" in the state`)))
}
