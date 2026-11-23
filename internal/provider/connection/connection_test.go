package connection

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

func TestStatusValidation(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		status  string
		wantErr bool
	}{
		{status: "ACTIVE"},
		{status: "INACTIVE"},
		{status: "INACTIVE ", wantErr: true},
		{status: "active", wantErr: true},
		{status: "DELETED", wantErr: true},
	} {
		t.Run(tt.status, func(t *testing.T) {
			t.Parallel()
			config := terraform.NewResourceConfigRaw(map[string]any{
				"cluster_id": 3,
				"datacenter": "AWS_US_EAST_1",
				"type":       "AWS_TGW_ATTACHMENT",
				"cidrlist":   []any{"10.0.0.0/16"},
				"data":       map[string]any{"tgwid": "tgw-1", "ramarn": "arn:aws:ram::1:resource-share/1"},
				"status":     tt.status,
			})

			diags := ResourceClusterConnection().Validate(config)

			if !tt.wantErr {
				require.False(t, diags.HasError(), "%v", diags)
				return
			}
			// Only the status may be wrong, so the only error is about it.
			require.Len(t, diags, 1, "%v", diags)
			require.Contains(t, diags[0].Summary, "expected status to be one of")
		})
	}
}

// The API does not change the status of PrivateLink and Private Service
// Connect connections, so INACTIVE must fail in plan, before the create.
func TestStatusChangeable(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		connType, status string
		wantErr          bool
	}{
		{connType: "AWS_TGW_ATTACHMENT", status: "INACTIVE"},
		{connType: "AWS_PRIVATE_LINK", status: "ACTIVE"},
		{connType: "AWS_PRIVATE_LINK", status: "INACTIVE", wantErr: true},
		{connType: "GCP_PRIVATE_SERVICE_CONNECT", status: "INACTIVE", wantErr: true},
	} {
		t.Run(tt.connType+"/"+tt.status, func(t *testing.T) {
			t.Parallel()
			config := terraform.NewResourceConfigRaw(map[string]any{
				"cluster_id": 3,
				"datacenter": "AWS_US_EAST_1",
				"type":       tt.connType,
				"cidrlist":   []any{"10.0.0.0/16"},
				"data":       map[string]any{"key": "value"},
				"status":     tt.status,
			})

			_, err := ResourceClusterConnection().Diff(context.Background(), nil, config, nil)

			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, `status "INACTIVE" is not supported for `+tt.connType)
		})
	}
}

// Until a status change takes effect, the API can still return the old
// status. The wait must keep waiting then, not fail.
func TestConnectionPendingStatuses(t *testing.T) {
	t.Parallel()
	require.Contains(t, connectionPendingStatuses("INACTIVE"), "ACTIVE")
	require.NotContains(t, connectionPendingStatuses("INACTIVE"), "INACTIVE")
	require.Contains(t, connectionPendingStatuses("ACTIVE"), "INACTIVE")
	require.NotContains(t, connectionPendingStatuses("ACTIVE"), "ACTIVE")
	require.ElementsMatch(t, []string{"PENDING", "INIT", "DELETING"}, connectionPendingStatuses("DELETED"))
}

// TestFindConnectionWithoutClusterID searches the clusters of the account for
// a connection, as an import does. The API fails the lookup in a public
// cluster, and a cluster without a datacenter can be public. A miss is not
// errNotFound while a cluster that was not read may have the connection.
func TestFindConnectionWithoutClusterID(t *testing.T) {
	t.Parallel()

	const (
		// The API omits dcCount for a cluster without a datacenter.
		cluster42 = `{"id":42,"status":"QUEUED"},`
		// unreadable is what the API sends for a cluster it could not read.
		unreadable = `{"error":{"code":"040023","message":"General Request Error","trace_id":"t1"}},`

		errNoDC = "cluster connection 77 was not found, but the search skipped clusters that may have it " +
			"(without an ACTIVE datacenter: 42): check them, and try again when they can be read"
		errUnreadable = "cluster connection 77 was not found, but the search skipped clusters that may have it " +
			"(entries the API could not read: 1): check them, and try again when they can be read"
	)

	tests := []struct {
		name string
		// clusters is the cluster list, before cluster 43 with the connection.
		clusters string
		// lookupStatus answers the lookup in cluster 43 when not 200.
		lookupStatus int
		wantErr      string
		wantNotFound bool
	}{
		{
			name:     "a cluster without a datacenter comes first",
			clusters: cluster42,
		},
		{
			name:     "the API could not read a cluster",
			clusters: unreadable,
		},
		{
			name:         "the lookup fails",
			lookupStatus: http.StatusInternalServerError,
			wantErr:      "error reading cluster connection 77",
		},
		{
			name:         "no cluster has the connection",
			lookupStatus: http.StatusNotFound,
			wantErr:      "not found",
			wantNotFound: true,
		},
		{
			name:         "a cluster without a datacenter may have the connection",
			clusters:     cluster42,
			lookupStatus: http.StatusNotFound,
			wantErr:      errNoDC,
		},
		{
			name:         "a cluster the API could not read may have the connection",
			clusters:     unreadable,
			lookupStatus: http.StatusNotFound,
			wantErr:      errUnreadable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu       sync.Mutex
				requests []string
			)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				requests = append(requests, r.URL.Path)
				mu.Unlock()

				switch r.Method + " " + r.URL.Path {
				case "GET /account/7/clusters":
					// The API omits dcCount for a cluster without a datacenter.
					_, _ = w.Write([]byte(`{"data":{"clusters":[` + tt.clusters + `{"id":43,"dcCount":1}]}}`))
				case "GET /account/7/cluster/42/network/vpc/connection/77":
					// What the API answers for a public cluster.
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":"000000"}`))
				case "GET /account/7/cluster/43/network/vpc/connection/77":
					if tt.lookupStatus != 0 {
						w.WriteHeader(tt.lookupStatus)
						_, _ = w.Write([]byte(`{"error":"040023"}`))
						return
					}
					_, _ = w.Write([]byte(`{"data":{"id":77,"name":"conn"}}`))
				case "GET /account/7/cluster/43":
					_, _ = w.Write([]byte(`{"data":{"cluster":{"id":43,"dc":{"id":5},"dataCenters":[{"id":5}]}}}`))
				case "GET /account/7/cluster/43/dc/5":
					_, _ = w.Write([]byte(`{"data":{"id":5}}`))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()

			endpoint, err := url.Parse(srv.URL)
			require.NoError(t, err)

			client := &scylla.Client{
				Endpoint:   endpoint,
				Headers:    make(http.Header),
				HTTPClient: srv.Client(),
				Retry:      retrier.New(nil, nil),
				RetryOnce:  retrier.New(nil, nil),
				AccountID:  7,
			}

			cluster, connection, err := findConnection(t.Context(), client, 0, 77)

			mu.Lock()
			defer mu.Unlock()
			for _, path := range requests {
				require.False(t, strings.HasPrefix(path, "/account/7/cluster/42/"), "read cluster 42: %v", requests)
			}

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Equal(t, tt.wantNotFound, errors.Is(err, errNotFound), "errNotFound reports a missing connection")
				require.Nil(t, cluster)
				require.Nil(t, connection)
				return
			}

			require.NoError(t, err)
			require.Equal(t, int64(43), cluster.ID)
			require.Equal(t, int64(77), connection.ID)
		})
	}
}
