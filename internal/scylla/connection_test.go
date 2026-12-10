package scylla_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const testPrincipal = "arn:aws:iam::123456789012:root"

func TestGetConnectionDecodesWireKeys(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection/12"
	srv := scyllatest.New(t)

	srv.Handle(http.MethodGet, path, func(*http.Request, []byte) scyllatest.Response {
		return scyllatest.Response{
			Data: map[string]any{
				"id":          12,
				"name":        "pl",
				"clusterId":   3,
				"clusterDcid": 5,
				"type":        "AWS_PRIVATE_LINK",
				"status":      "ACTIVE",
				"data": map[string]any{
					"allowedPrincipals":        []string{testPrincipal},
					"tls":                      true,
					"proxyProtocolV2":          false,
					"serviceName":              "com.amazonaws.vpce.us-east-1.vpce-svc-0abc",
					"privateDnsName":           "pl.example.com",
					"clientRoutesConnectionId": "cr-1",
				},
				"error": map[string]any{"code": "080024", "message": "x", "traceId": "t"},
			},
		}
	})

	got, err := srv.Client(t).GetConnection(context.Background(), 3, 12)

	require.NoError(t, err)
	require.EqualValues(t, 12, got.ID)
	require.Equal(t, "pl", got.Name)
	require.EqualValues(t, 5, got.ClusterDCID)
	require.Equal(t, "AWS_PRIVATE_LINK", got.Type)
	require.Equal(t, "ACTIVE", got.Status)
	require.Equal(t, []string{testPrincipal}, got.Data.AllowedPrincipals)
	require.NotNil(t, got.Data.TLS)
	require.True(t, *got.Data.TLS)
	require.NotNil(t, got.Data.ProxyProtocolV2)
	require.False(t, *got.Data.ProxyProtocolV2)
	require.Equal(t, "com.amazonaws.vpce.us-east-1.vpce-svc-0abc", got.Data.ServiceName)
	require.Equal(t, "pl.example.com", got.Data.PrivateDNSName)
	require.Equal(t, "cr-1", got.Data.ClientRoutesConnectionID)
	require.NotNil(t, got.Error)
	require.Equal(t, "080024", got.Error.Code)
	require.Equal(t, "x", got.Error.Message)
	require.Len(t, srv.CallsTo(http.MethodGet, path), 1)
}

func TestGetConnectionGone(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection/12"
	srv := scyllatest.New(t)

	srv.Error(http.MethodGet, path, "083002")
	got, err := srv.Client(t).GetConnection(context.Background(), 3, 12)

	require.Nil(t, got)
	require.True(t, scylla.IsConnectionGone(err))
}

func TestListConnectionsFiltersType(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection"
	row := func(id int, typ string, data map[string]any) map[string]any {
		return map[string]any{
			"id":          id,
			"name":        "c",
			"clusterId":   3,
			"clusterDcid": 5,
			"type":        typ,
			"status":      "ACTIVE",
			"data":        data,
		}
	}
	srv := scyllatest.New(t)

	srv.Reply(http.MethodGet, path, map[string]any{
		"connections": []any{
			row(20, "AWS_TGW_ATTACHMENT", map[string]any{
				"tgwid":  "tgw-1",
				"ramarn": "arn:aws:ram::1:resource-share/1",
			}),
			row(21, "AWS_PRIVATE_LINK", map[string]any{"serviceName": "a"}),
			row(30, "GCP_PRIVATE_SERVICE_CONNECT", map[string]any{
				"consumerProjects":     []any{map[string]any{"projectId": "p", "connectionLimit": 0}},
				"connectionPreference": "ACCEPT_MANUAL",
			}),
			row(22, "AWS_PRIVATE_LINK", map[string]any{"serviceName": "b"}),
		},
	})

	got, err := srv.Client(t).ListConnections(context.Background(), 3, "AWS_PRIVATE_LINK")

	require.NoError(t, err)

	var ids []int64
	for _, c := range got {
		ids = append(ids, c.ID)
	}

	require.Equal(t, []int64{21, 22}, ids)
	require.Len(t, srv.CallsTo(http.MethodGet, path), 1)
}

func TestListConnectionsClusterGone(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection"
	srv := scyllatest.New(t)

	srv.Error(http.MethodGet, path, "040001")
	got, err := srv.Client(t).ListConnections(context.Background(), 3, "AWS_PRIVATE_LINK")

	require.Nil(t, got)
	require.True(t, scylla.IsConnectionGone(err))
}

func TestIsConnectionGone(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "connection deleted", err: &scylla.APIError{Code: "083002"}, want: true},
		{name: "object deleted", err: &scylla.APIError{Code: "040001"}, want: true},
		{name: "other code", err: &scylla.APIError{Code: "080022"}, want: false},
		{
			name: "gateway not found",
			err:  &scylla.APIError{Message: "NOT_FOUND", StatusCode: http.StatusNotFound},
			want: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.want, scylla.IsConnectionGone(tt.err))
			require.Equal(t, tt.want, scylla.IsConnectionGone(fmt.Errorf("x: %w", tt.err)))
		})
	}
}

func TestHasAPICode(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		err      error
		wantCode string
	}{
		{name: "coded error", err: &scylla.APIError{Code: "080022"}, wantCode: "080022"},
		{name: "unknown error text", err: &scylla.APIError{Message: "UNKNOWN_ERROR"}},
		{name: "plain error", err: errors.New("dial tcp: refused")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.wantCode, scylla.APICode(tt.err))
			require.Equal(t, tt.wantCode != "", scylla.HasAPICode(tt.err))
			require.Equal(t, tt.wantCode, scylla.APICode(fmt.Errorf("x: %w", tt.err)))
		})
	}
}

func TestCreateConnection(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection"
	setup := func(t *testing.T) *scyllatest.Server {
		srv := scyllatest.New(t)
		srv.Reply(http.MethodPost, path, map[string]any{"id": 91, "connectionId": 12, "status": "QUEUED"})
		return srv
	}

	t.Run("returns both ids", func(t *testing.T) {
		t.Parallel()

		srv := setup(t)
		req := &model.ConnectionCreate{Name: "pl"}
		connID, reqID, err := srv.Client(t).CreateConnection(context.Background(), 3, req)

		require.NoError(t, err)
		require.EqualValues(t, 12, connID)
		require.EqualValues(t, 91, reqID)
		require.Len(t, srv.Calls(), 1)
	})

	t.Run("answer without ids may have run", func(t *testing.T) {
		t.Parallel()

		srv := scyllatest.New(t)
		srv.Reply(http.MethodPost, path, map[string]any{"status": "QUEUED"})
		_, _, err := srv.Client(t).CreateConnection(context.Background(), 3, &model.ConnectionCreate{Name: "pl"})

		require.Error(t, err)
		require.False(t, scylla.HasAPICode(err))
	})

	t.Run("body", func(t *testing.T) {
		t.Parallel()

		srv := setup(t)
		tls := false

		_, _, err := srv.Client(t).CreateConnection(context.Background(), 3, &model.ConnectionCreate{
			Name:        "pl",
			ClusterDCID: 5,
			Type:        "AWS_PRIVATE_LINK",
			Data:        model.ConnectionSettings{TLS: &tls, AllowedPrincipals: []string{testPrincipal}},
		})

		require.NoError(t, err)
		body := scyllatest.Body[map[string]any](t, srv.CallsTo(http.MethodPost, path)[0])
		require.Equal(t, map[string]any{
			"name":        "pl",
			"clusterDcId": float64(5),
			"type":        "AWS_PRIVATE_LINK",
			"data":        map[string]any{"tls": false, "allowedPrincipals": []any{testPrincipal}},
		}, body)
	})
}

func TestPatchConnection(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection/12"
	setup := func(t *testing.T) *scyllatest.Server {
		srv := scyllatest.New(t)
		srv.Reply(http.MethodPatch, path, map[string]any{"id": 92, "status": "QUEUED"})
		return srv
	}

	for _, tt := range []struct {
		name     string
		req      *model.ConnectionPatch
		wantBody map[string]any
	}{
		{
			name:     "name only",
			req:      &model.ConnectionPatch{Name: "n2"},
			wantBody: map[string]any{"name": "n2"},
		},
		{
			name: "principals only",
			req: &model.ConnectionPatch{
				Data: &model.ConnectionSettings{AllowedPrincipals: []string{testPrincipal}},
			},
			wantBody: map[string]any{"data": map[string]any{"allowedPrincipals": []any{testPrincipal}}},
		},
		{
			name:     "empty principals are not sent",
			req:      &model.ConnectionPatch{Data: &model.ConnectionSettings{AllowedPrincipals: []string{}}},
			wantBody: map[string]any{"data": map[string]any{}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := setup(t)
			reqID, err := srv.Client(t).PatchConnection(context.Background(), 3, 12, tt.req)

			require.NoError(t, err)
			require.EqualValues(t, 92, reqID)
			require.Len(t, srv.Calls(), 1)
			body := scyllatest.Body[map[string]any](t, srv.CallsTo(http.MethodPatch, path)[0])
			require.Equal(t, tt.wantBody, body)
		})
	}
}

func TestDeleteConnection(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection/12"
	srv := scyllatest.New(t)

	srv.Reply(http.MethodDelete, path, map[string]any{"id": 93, "status": "QUEUED"})
	reqID, err := srv.Client(t).DeleteConnection(context.Background(), 3, 12)

	require.NoError(t, err)
	require.EqualValues(t, 93, reqID)
	require.Len(t, srv.Calls(), 1)
}

func TestConnectionRequestAnswerWithoutID(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/3/network/vpc/connection/12"
	for _, tt := range []struct {
		name   string
		method string
		call   func(context.Context, *scylla.Client) error
	}{
		{
			name:   "patch",
			method: http.MethodPatch,
			call: func(ctx context.Context, c *scylla.Client) error {
				_, err := c.PatchConnection(ctx, 3, 12, &model.ConnectionPatch{Name: "n2"})
				return err
			},
		},
		{
			name:   "delete",
			method: http.MethodDelete,
			call: func(ctx context.Context, c *scylla.Client) error {
				_, err := c.DeleteConnection(ctx, 3, 12)
				return err
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := scyllatest.New(t)
			srv.Reply(tt.method, path, map[string]any{"status": "QUEUED"})
			err := tt.call(context.Background(), srv.Client(t))

			require.Error(t, err)
			require.False(t, scylla.HasAPICode(err))
		})
	}
}

func TestConnectionWritesAreNotSentAgain(t *testing.T) {
	t.Parallel()

	const base = "/account/1/cluster/3/network/vpc/connection"
	for _, tt := range []struct {
		name    string
		method  string
		path    string
		success scyllatest.Response
		call    func(context.Context, *scylla.Client) error
	}{
		{
			"create", http.MethodPost, base,
			scyllatest.Response{Data: map[string]any{"id": 91, "connectionId": 12}},
			func(ctx context.Context, c *scylla.Client) error {
				_, _, err := c.CreateConnection(ctx, 3, &model.ConnectionCreate{Name: "pl"})
				return err
			},
		},
		{
			"patch", http.MethodPatch, base + "/12",
			scyllatest.Response{Data: map[string]any{"id": 92}},
			func(ctx context.Context, c *scylla.Client) error {
				_, err := c.PatchConnection(ctx, 3, 12, &model.ConnectionPatch{Name: "n2"})
				return err
			},
		},
		{
			"recreate", http.MethodPut, base + "/12",
			scyllatest.Response{Data: map[string]any{"id": 94}},
			func(ctx context.Context, c *scylla.Client) error {
				_, err := c.RecreateConnection(ctx, 3, 12, &model.ClusterConnectionRecreateRequest{Name: "tgw"})
				return err
			},
		},
		{
			"delete", http.MethodDelete, base + "/12",
			scyllatest.Response{Data: map[string]any{"id": 93}},
			func(ctx context.Context, c *scylla.Client) error {
				_, err := c.DeleteConnection(ctx, 3, 12)
				return err
			},
		},
	} {
		for _, ans := range []struct {
			name      string
			first     scyllatest.Response
			wantErr   bool
			wantCalls int
			wantCode  string
		}{
			{
				name:      "gateway timeout",
				first:     scyllatest.Response{Status: http.StatusGatewayTimeout},
				wantErr:   true,
				wantCalls: 1,
			},
			{
				name:      "coded answer",
				first:     scyllatest.Response{Error: "080022"},
				wantErr:   true,
				wantCalls: 1,
				wantCode:  "080022",
			},
			{
				name:      "too many requests is sent again",
				first:     scyllatest.Response{Status: http.StatusTooManyRequests},
				wantCalls: 2,
			},
		} {
			t.Run(tt.name+"/"+ans.name, func(t *testing.T) {
				t.Parallel()

				srv := scyllatest.New(t)
				srv.Sequence(tt.method, tt.path, ans.first, tt.success)

				c := srv.Client(t)
				backoff := retrier.ConstantBackoff(3, time.Millisecond)
				c.Retry = retrier.New(backoff, scylla.DefaultClassifier)
				c.RetryOnce = retrier.New(backoff, scylla.OnceClassifier)

				err := tt.call(context.Background(), c)

				require.Len(t, srv.CallsTo(tt.method, tt.path), ans.wantCalls)
				if !ans.wantErr {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				require.Equal(t, ans.wantCode, scylla.APICode(err))
			})
		}
	}
}
