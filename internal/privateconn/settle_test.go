package privateconn_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const (
	connPath = "/account/1/cluster/3/network/vpc/connection/12"
	reqPath  = "/account/1/cluster/request/91"
)

// reqAnswer is the answer of the request route.
func reqAnswer(status string) scyllatest.Response {
	return scyllatest.Response{Data: model.ClusterRequest{ID: 91, ClusterID: 3, Status: status}}
}

// connAnswer is a hand-made connection answer with wire keys.
func connAnswer(status string) scyllatest.Response {
	return updConn(status, "pl", "", principalA)
}

func apiError(code string) scyllatest.Response {
	return scyllatest.Response{Error: code}
}

// pollStep is what the API answers to one poll: the request, then the
// connection.
type pollStep struct {
	req  scyllatest.Response
	conn scyllatest.Response
}

func step(reqStatus, connStatus string) pollStep {
	return pollStep{req: reqAnswer(reqStatus), conn: connAnswer(connStatus)}
}

// connFails is a poll in which the connection answer is res and the request
// is IN_PROGRESS.
func connFails(res scyllatest.Response) pollStep {
	return pollStep{req: reqAnswer("IN_PROGRESS"), conn: res}
}

// cancelAfter returns a cancel function for scyllatest.CancelOnResponse that
// ends the context after the n-th answer of the API, so that a wait ends
// after a known call, without a timer.
func cancelAfter(n int32, cancel context.CancelFunc) context.CancelFunc {
	var answers atomic.Int32
	return func() {
		if answers.Add(1) == n {
			cancel()
		}
	}
}

// deadlineAfter returns a context that ends after the n-th answer of the API
// to c, and stops c from polling again before that.
func deadlineAfter(t *testing.T, c *scylla.Client, n int32) context.Context {
	t.Helper()
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	scyllatest.CancelOnResponse(c, cancelAfter(n, cancel))

	return ctx
}

// override sets *p to v for the test and restores it after.
func override[T any](t *testing.T, p *T, v T) {
	t.Helper()
	old := *p
	t.Cleanup(func() { *p = old })
	*p = v
}

func TestSettle(t *testing.T) {
	gone := apiError("083002")
	unknown := apiError("UNKNOWN_ERROR")
	notFound := scyllatest.Response{Status: http.StatusNotFound, Error: "NOT_FOUND"}

	tests := []struct {
		name  string
		steps []pollStep
		reqID int64
		op    privateconn.Op
		want  privateconn.End
		// polls is the number of reads of the connection, and of the request
		// when reqID is not 0; zero skips the check.
		polls     int
		lostAfter time.Duration
		deadline  bool   // the context ends after the first pass
		wantConn  string // status of Result.Conn; empty skips the check
		checkReq  bool
		wantReq   string // status of Result.Req when checkReq is set
		wantErr   bool
	}{
		{
			name: "create_completes",
			steps: []pollStep{
				step("QUEUED", "PENDING"),
				step("IN_PROGRESS", "PENDING"),
				step("COMPLETED", "ACTIVE"),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 3,
			wantConn: "ACTIVE", checkReq: true, wantReq: "COMPLETED",
		},
		{
			name: "active_while_open_is_not_final",
			steps: []pollStep{
				step("IN_PROGRESS", "ACTIVE"),
				step("FAILED", "FAILED"),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndFailed, polls: 2,
		},
		{
			name:  "request_failed_connection_active",
			steps: []pollStep{step("FAILED", "ACTIVE")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 1,
			checkReq: true, wantReq: "FAILED",
		},
		{
			name:  "request_completed_connection_failed",
			steps: []pollStep{step("COMPLETED", "FAILED")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndFailed, polls: 1,
		},
		{
			name: "completed_but_pending_keeps_waiting",
			steps: []pollStep{
				step("COMPLETED", "PENDING"),
				step("COMPLETED", "ACTIVE"),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 2,
		},
		{
			name:  "request_failed_connection_pending",
			steps: []pollStep{step("FAILED", "PENDING")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndRequestDead, polls: 1,
			checkReq: true, wantReq: "FAILED",
		},
		{
			name:  "ended_status_init",
			steps: []pollStep{step("INIT", "ACTIVE")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 1,
			checkReq: true, wantReq: "INIT",
		},
		{
			name:  "ended_status_empty",
			steps: []pollStep{step("", "ACTIVE")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 1,
			checkReq: true, wantReq: "",
		},
		{
			name:  "ended_status_unknown",
			steps: []pollStep{step("X", "ACTIVE")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 1,
			checkReq: true, wantReq: "X",
		},
		{
			name:  "unknown_request_status_with_pending_is_dead",
			steps: []pollStep{step("X", "PENDING")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndRequestDead, polls: 1,
		},
		{
			name: "repair_not_started",
			steps: []pollStep{
				step("QUEUED", "FAILED"),
				step("QUEUED", "FAILED"),
				step("QUEUED", "FAILED"),
				step("IN_PROGRESS", "PENDING"),
				step("COMPLETED", "ACTIVE"),
			},
			reqID: 91, op: privateconn.OpUpdate, want: privateconn.EndActive, polls: 5,
		},
		{
			name:  "deleting_during_update",
			steps: []pollStep{step("IN_PROGRESS", "DELETING")},
			reqID: 91, op: privateconn.OpUpdate, want: privateconn.EndDeleting, polls: 1,
		},
		{
			name:  "gone_083002",
			steps: []pollStep{connFails(gone)},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndGone, polls: 1,
		},
		{
			name:  "gone_040001",
			steps: []pollStep{connFails(apiError("040001"))},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndGone, polls: 1,
		},
		{
			name: "delete_completed_then_gone",
			steps: []pollStep{
				step("COMPLETED", "DELETING"),
				connFails(gone),
			},
			reqID: 91, op: privateconn.OpDelete, want: privateconn.EndGone, polls: 2,
		},
		{
			name:  "delete_request_failed",
			steps: []pollStep{step("FAILED", "DELETING")},
			reqID: 91, op: privateconn.OpDelete, want: privateconn.EndRequestDead, polls: 1,
		},
		{
			name: "no_request",
			steps: []pollStep{
				{conn: connAnswer("PENDING")},
				{conn: connAnswer("PENDING")},
				{conn: connAnswer("ACTIVE")},
			},
			op: privateconn.OpCreate, want: privateconn.EndActive, polls: 3,
		},
		{
			name: "no_request_delete",
			steps: []pollStep{
				{conn: connAnswer("DELETING")},
				{conn: connAnswer("DELETING")},
				{conn: gone},
			},
			op: privateconn.OpDelete, want: privateconn.EndGone, polls: 3,
		},
		{
			name: "transient_coded_poll_error",
			steps: []pollStep{
				connFails(unknown),
				connFails(apiError("040003")),
				step("COMPLETED", "ACTIVE"),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 3,
		},
		{
			name: "request_poll_error_skips_the_pass",
			steps: []pollStep{
				{req: unknown, conn: connAnswer("ACTIVE")},
				step("COMPLETED", "ACTIVE"),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 2,
		},
		{
			name:  "coded_poll_errors_past_the_limit",
			steps: []pollStep{connFails(apiError("082003"))},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndLost,
			lostAfter: 20 * time.Millisecond, wantErr: true,
		},
		{
			name:  "request_poll_errors_past_the_limit",
			steps: []pollStep{{req: unknown, conn: connAnswer("PENDING")}},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndLost,
			lostAfter: 20 * time.Millisecond, wantErr: true,
		},
		{
			name:  "http_404_is_not_gone",
			steps: []pollStep{connFails(notFound)},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndLost,
			lostAfter: 20 * time.Millisecond, wantErr: true,
		},
		{
			name:  "token_denied",
			steps: []pollStep{connFails(apiError("000002"))},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndLost, polls: 1,
			wantErr: true,
		},
		{
			name:  "token_denied_on_request",
			steps: []pollStep{{req: apiError("000002"), conn: connAnswer("PENDING")}},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndLost, polls: 1,
			checkReq: true, wantReq: "",
			wantErr: true,
		},
		{
			name: "lost_keeps_the_last_good_answers",
			steps: []pollStep{
				step("QUEUED", "PENDING"),
				connFails(unknown),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndLost,
			lostAfter: 20 * time.Millisecond, wantErr: true,
			wantConn: "PENDING", checkReq: true, wantReq: "IN_PROGRESS",
		},
		{
			name:  "deadline",
			steps: []pollStep{step("IN_PROGRESS", "PENDING")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndTimeout, polls: 2,
			deadline: true,
			wantConn: "PENDING", checkReq: true, wantReq: "IN_PROGRESS",
		},
		{
			name: "deadline_last_pass_sees_active",
			steps: []pollStep{
				step("IN_PROGRESS", "PENDING"),
				step("COMPLETED", "ACTIVE"),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndActive, polls: 2,
			deadline: true,
		},
		{
			name: "deadline_last_pass_fails_keeps_good_answers",
			steps: []pollStep{
				step("IN_PROGRESS", "PENDING"),
				connFails(unknown),
			},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndTimeout, polls: 2,
			deadline: true,
			wantConn: "PENDING", checkReq: true, wantReq: "IN_PROGRESS", wantErr: true,
		},
		{
			name:  "unknown_connection_status_init",
			steps: []pollStep{step("IN_PROGRESS", "INIT")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndUnknownStatus, polls: 1,
		},
		{
			name:  "unknown_connection_status_inactive",
			steps: []pollStep{step("COMPLETED", "INACTIVE")},
			reqID: 91, op: privateconn.OpCreate, want: privateconn.EndUnknownStatus, polls: 1,
		},
		{
			name:  "unknown_connection_status_other",
			steps: []pollStep{step("IN_PROGRESS", "X")},
			reqID: 91, op: privateconn.OpUpdate, want: privateconn.EndUnknownStatus, polls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			override(t, &privateconn.FinalPass, time.Second)
			if tt.lostAfter != 0 {
				override(t, &privateconn.LostAfter, tt.lostAfter)
			}

			srv := scyllatest.New(t)
			var reqs, conns []scyllatest.Response
			for _, s := range tt.steps {
				reqs = append(reqs, s.req)
				conns = append(conns, s.conn)
			}
			srv.Sequence(http.MethodGet, connPath, conns...)
			if tt.reqID != 0 {
				srv.Sequence(http.MethodGet, reqPath, reqs...)
			}
			c := srv.Client(t)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if tt.deadline {
				c.PollInterval = time.Hour
				scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))
			}

			res := privateconn.Settle(ctx, c, 3, 12, tt.reqID, tt.op)

			require.Equal(t, tt.want, res.End)
			require.NotErrorIs(t, res.Err, context.DeadlineExceeded)
			require.Equal(t, tt.wantErr, res.Err != nil)
			if tt.polls != 0 {
				require.Len(t, srv.CallsTo(http.MethodGet, connPath), tt.polls)
				if tt.reqID != 0 {
					require.Len(t, srv.CallsTo(http.MethodGet, reqPath), tt.polls)
				}
			}
			if tt.reqID == 0 {
				require.Nil(t, res.Req)
			}
			if tt.wantConn != "" {
				require.NotNil(t, res.Conn)
				require.Equal(t, tt.wantConn, res.Conn.Status)
			}
			if tt.checkReq {
				require.NotNil(t, res.Req)
				require.Equal(t, tt.wantReq, res.Req.Status)
				require.Equal(t, tt.reqID, res.Req.ID)
			}
		})
	}
}

func TestSettleLimitCountsFromLastGoodAnswer(t *testing.T) {
	const limit = 200 * time.Millisecond
	override(t, &privateconn.LostAfter, limit)

	srv := scyllatest.New(t)
	start := time.Now()
	var failed atomic.Bool
	srv.Handle(http.MethodGet, connPath, func(*http.Request, []byte) scyllatest.Response {
		switch {
		case time.Since(start) < 2*limit:
			return connAnswer("PENDING")
		case !failed.Swap(true):
			return apiError("UNKNOWN_ERROR")
		default:
			return connAnswer("ACTIVE")
		}
	})

	res := privateconn.Settle(t.Context(), srv.Client(t), 3, 12, 0, privateconn.OpCreate)

	require.Equal(t, privateconn.EndActive, res.End)
}
