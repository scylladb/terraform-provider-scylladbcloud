package scylla

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func TestListClusters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		clusters string
		// status answers the list request when not 200.
		status         int
		want           []model.ClusterSummary
		wantUnreadable int
		wantErr        string
	}{
		{
			// The API omits dcCount for a cluster without a datacenter.
			name: "a cluster without a datacenter",
			clusters: `[{"id":42,"status":"QUEUED","scyllaVersion":"2025.1.0","dataCenters":null},` +
				`{"id":43,"status":"ACTIVE","scyllaVersion":"2025.1.0","dcCount":1,"dataCenters":[{"id":5}]}]`,
			want: []model.ClusterSummary{{ID: 42, Status: "QUEUED"}, {ID: 43, Status: "ACTIVE", DCCount: 1}},
		},
		{
			// The API sends an error instead of the cluster fields, and no ID.
			name: "a cluster the API could not read",
			clusters: `[{"id":42},{"error":{"code":"040023","message":"General Request Error","trace_id":"t1"}},` +
				`{"id":43,"dcCount":1}]`,
			want:           []model.ClusterSummary{{ID: 42}, {ID: 43, DCCount: 1}},
			wantUnreadable: 1,
		},
		{
			name:    "the list fails",
			status:  http.StatusInternalServerError,
			wantErr: "040601",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method+" "+r.URL.Path != "GET /account/7/clusters" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					return
				}
				// With enriched=true, the API also reads the nodes of each X Cloud
				// cluster, and one failed read fails the whole list.
				if r.URL.RawQuery != "" {
					t.Errorf("query = %q, want none", r.URL.RawQuery)
				}
				if tt.status != 0 {
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte(`{"error":"040601"}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"clusters":` + tt.clusters + `}}`))
			}))
			defer srv.Close()

			endpoint, err := url.Parse(srv.URL)
			require.NoError(t, err)

			c := &Client{
				Endpoint:   endpoint,
				Headers:    make(http.Header),
				HTTPClient: srv.Client(),
				Retry:      retrier.New(nil, nil),
				RetryOnce:  retrier.New(nil, nil),
				AccountID:  7,
			}

			clusters, unreadable, err := c.ListClusters(t.Context())
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Nil(t, clusters)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.want, clusters)
			require.Equal(t, tt.wantUnreadable, unreadable)
		})
	}
}
