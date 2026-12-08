package scylla

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// DefaultPollInterval is the PollInterval that NewClient sets.
const DefaultPollInterval = 10 * time.Second

// WaitClusterRequestEnd returns the cluster request once it has ended, with
// status COMPLETED or FAILED. It returns an error only when it cannot get the
// end status: an API error, a timeout or an unknown status. It checks the
// request at once, then every PollInterval.
func (c *Client) WaitClusterRequestEnd(ctx context.Context, requestID int64) (model.ClusterRequest, error) {
	t := time.NewTicker(c.PollInterval)
	defer t.Stop()

	for {
		r, err := c.GetClusterRequest(ctx, requestID)
		if err != nil {
			return r, fmt.Errorf("failed to get cluster request with ID %d: %w", requestID, err)
		}

		switch {
		case r.Completed(), r.Failed():
			return r, nil
		case strings.EqualFold(r.Status, "QUEUED"), strings.EqualFold(r.Status, "IN_PROGRESS"):
		default:
			return r, fmt.Errorf("cluster request ID %d has unknown status %q", r.ID, r.Status)
		}

		select {
		case <-t.C:
		case <-ctx.Done():
			return r, fmt.Errorf("cluster request ID %d is still %s (%s at %d%%): %w",
				r.ID, r.Status, r.RequestType, r.ProgressPercent, ctx.Err())
		}
	}
}

// AwaitClusterRequest returns once the cluster request has completed, or an
// error once it has failed.
func (c *Client) AwaitClusterRequest(ctx context.Context, requestID int64) error {
	r, err := c.WaitClusterRequestEnd(ctx, requestID)
	if err != nil {
		return err
	}
	if r.Failed() {
		return fmt.Errorf("cluster request ID %d failed (%s at %d%%): %s",
			r.ID, r.RequestType, r.ProgressPercent, r.ProgressDescription)
	}
	return nil
}

// ErrNoDeleteRequest means that a cluster has no DELETE_CLUSTER request.
var ErrNoDeleteRequest = errors.New("the cluster has no delete request")

// AwaitDeleteRequest returns once the delete request requestID of a cluster
// has completed, or the API answers 040001 (cluster DELETED).
func (c *Client) AwaitDeleteRequest(ctx context.Context, requestID int64) error {
	if err := c.AwaitClusterRequest(ctx, requestID); err != nil && !IsDeletedErr(err) {
		return err
	}
	return nil
}

// AwaitClusterDeleted returns once the last delete request of the cluster
// has completed, or the API answers 040001 (cluster DELETED). It returns
// ErrNoDeleteRequest when the cluster exists and has no delete request.
func (c *Client) AwaitClusterDeleted(ctx context.Context, clusterID int64) error {
	last, err := c.lastDeleteRequest(ctx, clusterID)
	switch {
	case IsDeletedErr(err):
		return nil
	case err != nil:
		return err
	case last == nil:
		return ErrNoDeleteRequest
	}
	return c.AwaitDeleteRequest(ctx, last.ID)
}

// lastDeleteRequest returns the newest DELETE_CLUSTER request of the
// cluster, or nil when the cluster has none.
func (c *Client) lastDeleteRequest(ctx context.Context, clusterID int64) (*model.ClusterRequest, error) {
	reqs, err := c.ListClusterRequest(ctx, clusterID, ListClusterRequestParams{Type: "DELETE_CLUSTER"})
	if err != nil || len(reqs) == 0 {
		return nil, err
	}
	last := slices.MaxFunc(reqs, func(a, b model.ClusterRequest) int { return cmp.Compare(a.ID, b.ID) })
	return &last, nil
}

// DeleteClusterAndWait deletes the cluster and returns once it is DELETED.
// The API only queues the delete, and it queues a second delete for a
// cluster that is PENDING_DELETE. So when a delete of the cluster is still
// QUEUED or IN_PROGRESS, for example after a destroy that timed out, it
// waits for that delete and does not send a new one.
func (c *Client) DeleteClusterAndWait(ctx context.Context, clusterID int64, name string, backupRetentionDays int) error {
	r, err := c.lastDeleteRequest(ctx, clusterID)
	switch {
	case IsDeletedErr(err):
		return nil
	case err != nil:
		return err
	case r == nil || !r.Open():
		r, err = c.DeleteCluster(ctx, clusterID, name, backupRetentionDays)
		switch {
		case IsDeletedErr(err):
			return nil
		case err != nil:
			return err
		}
	}
	if err := c.AwaitDeleteRequest(ctx, r.ID); err != nil {
		return fmt.Errorf("failed to wait for the delete of cluster %d: %w", clusterID, err)
	}
	return nil
}

// AwaitNoInProgressRequests returns once the cluster has no request in
// progress. It checks the cluster at once, then every PollInterval.
func (c *Client) AwaitNoInProgressRequests(ctx context.Context, clusterID int64) error {
	t := time.NewTicker(c.PollInterval)
	defer t.Stop()

	for {
		reqs, err := c.ListClusterRequest(ctx, clusterID, ListClusterRequestParams{Status: "IN_PROGRESS"})
		if err != nil || len(reqs) == 0 {
			return err
		}

		select {
		case <-t.C:
		case <-ctx.Done():
			r := reqs[0]
			return fmt.Errorf("cluster ID %d still has request ID %d in progress (%s at %d%%): %w",
				clusterID, r.ID, r.RequestType, r.ProgressPercent, ctx.Err())
		}
	}
}
