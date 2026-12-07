package scylla_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const requestPath = "/account/1/cluster/request/7"

func request(status string) scyllatest.Response {
	return scyllatest.Response{Data: model.ClusterRequest{ID: 7, Status: status}}
}

func ended(status, requestType string, percent int64, description string) scyllatest.Response {
	return scyllatest.Response{Data: model.ClusterRequest{
		ID: 7, Status: status, RequestType: requestType, ProgressPercent: percent, ProgressDescription: description,
	}}
}

func TestAwaitClusterRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		responses []scyllatest.Response
		wantErr   string
		exact     bool
		wantPolls int
	}{
		{name: "completed after progress", responses: []scyllatest.Response{request("QUEUED"), request("IN_PROGRESS"), request("COMPLETED")}, wantPolls: 3},
		{name: "status is case insensitive", responses: []scyllatest.Response{request("completed")}, wantPolls: 1},
		{name: "failed", responses: []scyllatest.Response{request("IN_PROGRESS"), request("FAILED")}, wantErr: "cluster request ID 7 failed", wantPolls: 2},
		{name: "failed with description", responses: []scyllatest.Response{ended("FAILED", "CREATE_CLUSTER", 30, "Registered error during request processing. Not enough capacity")}, wantErr: "cluster request ID 7 failed (CREATE_CLUSTER at 30%): Registered error during request processing. Not enough capacity", exact: true, wantPolls: 1},
		{name: "failed without description", responses: []scyllatest.Response{ended("FAILED", "RESIZE_CLUSTER", 0, "")}, wantErr: "cluster request ID 7 failed (RESIZE_CLUSTER at 0%): ", exact: true, wantPolls: 1},
		{name: "sent to support", responses: []scyllatest.Response{request("IN_PROGRESS"), ended("NOT_AUTOMATED", "RESIZE_CLUSTER", 0, "Scale-in is disabled")}, wantErr: "cluster request ID 7 ended with status NOT_AUTOMATED (RESIZE_CLUSTER at 0%): Scale-in is disabled", exact: true, wantPolls: 2},
		{name: "cancelled", responses: []scyllatest.Response{ended("CANCELLED", "RESIZE_CLUSTER", 0, "")}, wantErr: "cluster request ID 7 ended with status CANCELLED (RESIZE_CLUSTER at 0%)", exact: true, wantPolls: 1},
		{name: "unknown status", responses: []scyllatest.Response{request("PAUSED")}, wantErr: `cluster request ID 7 has unknown status "PAUSED"`, exact: true, wantPolls: 1},
		{name: "api error", responses: []scyllatest.Response{{Status: http.StatusOK, Error: "040001"}}, wantErr: "failed to get cluster request with ID 7", wantPolls: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodGet, requestPath, tt.responses...)

			err := srv.Client(t).AwaitClusterRequest(context.Background(), 7)
			switch {
			case tt.wantErr == "":
				require.NoError(t, err)
			case tt.exact:
				require.EqualError(t, err, tt.wantErr)
			default:
				require.ErrorContains(t, err, tt.wantErr)
			}
			require.Len(t, srv.CallsTo(http.MethodGet, requestPath), tt.wantPolls)
		})
	}
}

func TestAwaitClusterRequestChecksBeforeWaiting(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodGet, requestPath, request("COMPLETED"))
	c := srv.Client(t)
	c.PollInterval = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, c.AwaitClusterRequest(ctx, 7))
}

func TestAwaitClusterRequestTimeout(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodGet, requestPath, scyllatest.Response{Data: model.ClusterRequest{
		ID: 7, Status: "IN_PROGRESS", RequestType: "CREATE_CLUSTER", ProgressPercent: 85,
	}})
	// The context ends after the first check, while the wait waits an hour
	// for the next one.
	c := srv.Client(t)
	c.PollInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancel)

	err := c.AwaitClusterRequest(ctx, 7)
	require.ErrorIs(t, err, context.Canceled)
	require.EqualError(t, err, "cluster request ID 7 is still IN_PROGRESS (CREATE_CLUSTER at 85%): context canceled")
}

func TestDeleteClusterAndWait(t *testing.T) {
	t.Parallel()
	const (
		deletePath = "/account/1/cluster/3/delete"
		listPath   = "/account/1/cluster/3/request"
	)
	queued := scyllatest.Response{Data: model.ClusterRequest{ID: 7, Status: "QUEUED"}}
	deletes := func(reqs ...model.ClusterRequest) scyllatest.Response {
		return scyllatest.Response{Data: reqs}
	}

	tests := []struct {
		name string
		// listed is the answer to the list of the delete requests.
		listed scyllatest.Response
		// deleted is the answer to the delete, nil when no delete is sent.
		deleted *scyllatest.Response
		// polls are the answers to the polls of delete request 7.
		polls   []scyllatest.Response
		wantErr string
	}{
		{name: "completes", listed: deletes(), deleted: &queued, polls: []scyllatest.Response{request("IN_PROGRESS"), request("COMPLETED")}},
		{name: "cluster deleted during the wait", listed: deletes(), deleted: &queued, polls: []scyllatest.Response{request("IN_PROGRESS"), {Error: "040001"}}},
		{name: "fails", listed: deletes(), deleted: &queued, polls: []scyllatest.Response{request("IN_PROGRESS"), ended("FAILED", "DELETE_CLUSTER", 50, "boom")}, wantErr: "boom"},
		{name: "already deleted", listed: scyllatest.Response{Error: "040001"}},
		{name: "deleted before the delete", listed: deletes(), deleted: &scyllatest.Response{Error: "040001"}},
		// The API queues a second delete for a cluster that is
		// PENDING_DELETE, so an earlier delete that still runs, for example
		// after a destroy that timed out, gets no second delete.
		{
			name:   "delete in progress",
			listed: deletes(model.ClusterRequest{ID: 6, Status: "FAILED"}, model.ClusterRequest{ID: 7, Status: "IN_PROGRESS"}),
			polls:  []scyllatest.Response{request("IN_PROGRESS"), request("COMPLETED")},
		},
		{
			name:    "earlier delete failed",
			listed:  deletes(model.ClusterRequest{ID: 5, Status: "FAILED"}),
			deleted: &queued,
			polls:   []scyllatest.Response{request("COMPLETED")},
		},
		{
			name:    "earlier delete cancelled",
			listed:  deletes(model.ClusterRequest{ID: 5, Status: "CANCELLED"}),
			deleted: &queued,
			polls:   []scyllatest.Response{request("COMPLETED")},
		},
		{name: "list error", listed: scyllatest.Response{Error: "040802"}, wantErr: "040802"},
		{name: "delete error", listed: deletes(), deleted: &scyllatest.Response{Error: "040802"}, wantErr: "040802"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodGet, listPath, tt.listed)
			wantDeletes := 0
			if tt.deleted != nil {
				srv.Sequence(http.MethodPost, deletePath, *tt.deleted)
				wantDeletes = 1
			}
			if tt.polls != nil {
				srv.Sequence(http.MethodGet, requestPath, tt.polls...)
			}

			err := srv.Client(t).DeleteClusterAndWait(context.Background(), 3, "cluster-3", 7)

			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
			listed := srv.CallsTo(http.MethodGet, listPath)
			require.Len(t, listed, 1)
			require.Equal(t, "type=DELETE_CLUSTER", listed[0].Query)
			require.Len(t, srv.CallsTo(http.MethodPost, deletePath), wantDeletes)
			require.Len(t, srv.CallsTo(http.MethodGet, requestPath), len(tt.polls))
		})
	}
}

func TestAwaitNoInProgressRequests(t *testing.T) {
	t.Parallel()
	const path = "/account/1/cluster/3/request"
	busy := scyllatest.Response{Data: []model.ClusterRequest{{ID: 9, Status: "IN_PROGRESS"}}}
	idle := scyllatest.Response{Data: []model.ClusterRequest{}}

	t.Run("idle returns without waiting", func(t *testing.T) {
		t.Parallel()
		srv := scyllatest.New(t)
		srv.Sequence(http.MethodGet, path, idle)
		c := srv.Client(t)
		c.PollInterval = time.Hour

		require.NoError(t, c.AwaitNoInProgressRequests(context.Background(), 3))
		calls := srv.CallsTo(http.MethodGet, path)
		require.Len(t, calls, 1)
		require.Equal(t, "status=IN_PROGRESS", calls[0].Query)
	})

	t.Run("waits until idle", func(t *testing.T) {
		t.Parallel()
		srv := scyllatest.New(t)
		srv.Sequence(http.MethodGet, path, busy, busy, idle)

		require.NoError(t, srv.Client(t).AwaitNoInProgressRequests(context.Background(), 3))
		require.Len(t, srv.CallsTo(http.MethodGet, path), 3)
	})

	t.Run("timeout names the request in progress", func(t *testing.T) {
		t.Parallel()
		srv := scyllatest.New(t)
		srv.Sequence(http.MethodGet, path, scyllatest.Response{Data: []model.ClusterRequest{
			{ID: 9, Status: "IN_PROGRESS", RequestType: "RESIZE_CLUSTER", ProgressPercent: 50},
		}})
		c := srv.Client(t)
		c.PollInterval = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		scyllatest.CancelOnResponse(c, cancel)

		err := c.AwaitNoInProgressRequests(ctx, 3)
		require.ErrorIs(t, err, context.Canceled)
		require.EqualError(t, err, "cluster ID 3 still has request ID 9 in progress (RESIZE_CLUSTER at 50%): context canceled")
	})
}

func TestDefaultPollInterval(t *testing.T) {
	t.Parallel()
	require.Equal(t, 10*time.Second, scylla.DefaultPollInterval)
}
