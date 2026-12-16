package scylla_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// The API may run a cluster create that fails with a gateway error or a
// timeout. A second create then fails with "Cluster name is already used",
// and the first cluster runs outside Terraform.
func TestCreateClusterRetry(t *testing.T) {
	t.Parallel()
	ok := scyllatest.Response{Data: map[string]any{"requestId": 7}}
	for _, tt := range []struct {
		name        string
		first       scyllatest.Response
		timeout     bool // the client times out after it sends each request
		lookupFails bool // the API accepts the create, then the read of the request fails
		wantPosts   int
		wantUnknown bool
	}{
		// The cluster exists although the read fails with a 4xx, so the
		// error must not show that the API did not run the create.
		{name: "request read fails after the create", first: ok, lookupFails: true, wantPosts: 1, wantUnknown: true},
		{name: "bad gateway", first: scyllatest.Response{Status: http.StatusBadGateway}, wantPosts: 1, wantUnknown: true},
		{name: "service unavailable", first: scyllatest.Response{Status: http.StatusServiceUnavailable}, wantPosts: 1, wantUnknown: true},
		{name: "gateway timeout", first: scyllatest.Response{Status: http.StatusGatewayTimeout}, wantPosts: 1, wantUnknown: true},
		{name: "request timeout", first: scyllatest.Response{Status: http.StatusRequestTimeout}, wantPosts: 1, wantUnknown: true},
		{name: "client timeout", first: ok, timeout: true, wantPosts: 1, wantUnknown: true},
		{name: "too many requests is sent again", first: scyllatest.Response{Status: http.StatusTooManyRequests}, wantPosts: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			var n atomic.Int32
			srv.Handle(http.MethodPost, "/account/1/cluster", func(*http.Request, []byte) scyllatest.Response {
				if n.Add(1) > 1 {
					return ok
				}
				return tt.first
			})
			if tt.lookupFails {
				srv.Fail(http.MethodGet, "/account/1/cluster/request/7", http.StatusNotFound, "000000")
			} else {
				srv.Reply(http.MethodGet, "/account/1/cluster/request/7", model.ClusterRequest{ID: 7, ClusterID: 3})
			}

			c := srv.Client(t)
			c.RetryOnce = retrier.New(retrier.ConstantBackoff(3, time.Millisecond), scylla.OnceClassifier)
			if tt.timeout {
				// The read timeout is temporary, so DefaultClassifier
				// sends the create again.
				scyllatest.TimeOutAfterSend(c)
			}

			_, err := c.CreateCluster(context.Background(), &model.ClusterCreateRequest{ClusterName: "test"})

			require.Len(t, srv.CallsTo(http.MethodPost, "/account/1/cluster"), tt.wantPosts)
			require.Equal(t, tt.wantUnknown, scylla.MayHaveRun(err), "error: %v", err)
			if !tt.wantUnknown {
				require.NoError(t, err)
			}
		})
	}
}

// The notification email POST replaces the list, so a second send changes
// nothing. A gateway timeout must not fail it.
func TestSetNotificationEmailsRetry(t *testing.T) {
	t.Parallel()
	const path = "/account/1/notifications/email"
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodPost, path,
		scyllatest.Response{Status: http.StatusGatewayTimeout},
		scyllatest.Response{Data: map[string]any{}},
	)
	c := srv.Client(t)
	c.Retry = retrier.New(retrier.ConstantBackoff(3, time.Millisecond), scylla.DefaultClassifier)

	err := c.SetNotificationEmails(context.Background(), []string{"ops@example.com"})

	require.NoError(t, err)
	require.Len(t, srv.CallsTo(http.MethodPost, path), 2)
}

// No write that creates something or queues a cluster request is sent again
// after an answer that shows the API may have run it, also when the client
// retries other requests.
func TestWriteIsNotSentAgain(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		method string
		path   string
		call   func(context.Context, *scylla.Client) error
	}{
		{"DeleteCluster", http.MethodPost, "/account/1/cluster/3/delete", func(ctx context.Context, c *scylla.Client) error {
			_, err := c.DeleteCluster(ctx, 3, "test", 0)
			return err
		}},
		{"ResizeCluster", http.MethodPost, "/account/1/cluster/3/resize", func(ctx context.Context, c *scylla.Client) error {
			_, err := c.ResizeCluster(ctx, 3, 4, 5, 6)
			return err
		}},
		{"RenameCluster", http.MethodPatch, "/account/1/cluster/3/name", func(ctx context.Context, c *scylla.Client) error {
			_, err := c.RenameCluster(ctx, 3, "renamed")
			return err
		}},
		{"CreateAllowlistRule", http.MethodPost, "/account/1/cluster/3/network/firewall/allowed", func(ctx context.Context, c *scylla.Client) error {
			_, err := c.CreateAllowlistRule(ctx, 3, "192.0.2.1/32")
			return err
		}},
		{"CreateClusterVPCPeering", http.MethodPost, "/account/1/cluster/3/network/vpc/peer", func(ctx context.Context, c *scylla.Client) error {
			_, err := c.CreateClusterVPCPeering(ctx, 3, &model.VPCPeeringRequest{})
			return err
		}},
		{"CreateClusterConnection", http.MethodPost, "/account/1/cluster/3/network/vpc/connection", func(ctx context.Context, c *scylla.Client) error {
			_, err := c.CreateClusterConnection(ctx, 3, &model.ClusterConnectionCreateRequest{})
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Handle(tt.method, tt.path, func(*http.Request, []byte) scyllatest.Response {
				return scyllatest.Response{Status: http.StatusGatewayTimeout}
			})

			c := srv.Client(t)
			backoff := retrier.ConstantBackoff(3, time.Millisecond)
			c.Retry = retrier.New(backoff, scylla.DefaultClassifier)
			c.RetryOnce = retrier.New(backoff, scylla.OnceClassifier)

			err := tt.call(context.Background(), c)

			require.Error(t, err)
			require.Len(t, srv.CallsTo(tt.method, tt.path), 1)
		})
	}
}
