package privateconn

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// Settle waits until connection connID reaches a state the caller must act
// on. reqID is the cluster request that works on the connection; it is 0
// when no request is known, and then only the connection status counts. op
// changes only what DELETING means: it ends a create or an update wait, and
// it is expected in a delete. ctx bounds the wait and must carry a deadline.
//
// The first pass runs at once, then one runs every c.PollInterval. When ctx
// ends, one last pass runs on a context that ctx cannot cancel, so that a
// wait that ends at the very moment the work finishes still sees the result.
// Result.End is set on every return.
func Settle(ctx context.Context, c *scylla.Client, clusterID, connID, reqID int64, op Op) Result {
	w := &waiter{c: c, clusterID: clusterID, connID: connID, reqID: reqID, op: op, lastOK: time.Now()}
	if reqID != 0 {
		w.res.Req = &model.ClusterRequest{ID: reqID}
	}

	t := time.NewTicker(c.PollInterval)
	defer t.Stop()

	for {
		if end, ok := w.pass(ctx); ok {
			return w.result(end)
		}

		select {
		case <-ctx.Done():
			last, cancel := finalPass(ctx)
			defer cancel()

			end, ok := w.pass(last)
			if !ok {
				end = EndTimeout
			}

			return w.result(end)
		case <-t.C:
		}
	}
}

// finalPass returns the context of the last look after a wait ended. It
// ignores the cancellation of ctx, which is already done after a timeout.
func finalPass(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), FinalPass)
}

type waiter struct {
	c         *scylla.Client
	clusterID int64
	connID    int64
	reqID     int64
	op        Op

	res    Result
	lastOK time.Time
}

func (w *waiter) result(end End) Result {
	w.res.End = end
	return w.res
}

// pass reads the request, then the connection, and reports whether the wait
// is over, and why. It reads the request first, so that the connection it
// judges is never older than the request status.
func (w *waiter) pass(ctx context.Context) (End, bool) {
	var req model.ClusterRequest
	var reqErr error
	if w.reqID != 0 {
		req, reqErr = w.c.GetClusterRequest(ctx, w.reqID)
		if reqErr == nil {
			w.res.Req = &req
		}
	}

	conn, connErr := w.c.GetConnection(ctx, w.clusterID, w.connID)
	if connErr == nil {
		w.res.Conn = conn
	}

	if scylla.IsConnectionGone(connErr) {
		return EndGone, true
	}

	// Only this code ends the wait early, because the token cannot use the
	// cluster. Other coded errors come and go.
	const denied = "000002"
	if scylla.APICode(connErr) == denied || scylla.APICode(reqErr) == denied {
		w.res.Err = cmp.Or(connErr, reqErr)
		return EndLost, true
	}

	if connErr != nil || reqErr != nil {
		w.res.Err = cmp.Or(connErr, reqErr)
		if time.Since(w.lastOK) > LostAfter {
			return EndLost, true
		}

		return 0, false
	}

	w.lastOK = time.Now()
	w.res.Err = nil

	open := w.reqID != 0 && req.Open()
	dead := w.reqID != 0 && !req.Open() && !req.Completed()

	switch strings.ToUpper(conn.Status) {
	case "DELETING":
		switch {
		case w.op != OpDelete:
			return EndDeleting, true
		case dead:
			return EndRequestDead, true
		}
	case "PENDING":
		if dead {
			return EndRequestDead, true
		}
	case "ACTIVE":
		if !open {
			return EndActive, true
		}
	case "FAILED":
		// A repair that has not started yet leaves the connection FAILED
		// while its request is open.
		if !open {
			return EndFailed, true
		}
	default:
		return EndUnknownStatus, true
	}

	return 0, false
}
