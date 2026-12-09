package privateconn_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// deleted is a hand-made answer of the delete call.
func deleted() scyllatest.Response {
	return scyllatest.Response{Data: map[string]any{"id": 91}}
}

// delConn is a hand-made connection answer with wire keys.
func delConn(status string) scyllatest.Response {
	return updConn(status, "pl", "svc", principalA)
}

// delSetup returns a server whose connection route answers conns in turn (the
// first one is the answer of Read), whose request route answers reqs when
// given, and whose delete answers request 91.
func delSetup(
	t *testing.T,
	conns []scyllatest.Response,
	reqs ...scyllatest.Response,
) (*scyllatest.Server, *scylla.Client) {
	t.Helper()
	shorten(t)
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodGet, connPath, conns...)
	srv.Sequence(http.MethodDelete, connPath, deleted())
	if len(reqs) > 0 {
		srv.Sequence(http.MethodGet, reqPath, reqs...)
	}
	return srv, srv.Client(t)
}

func TestDeleteWaitsUntilGone(t *testing.T) {
	srv, c := delSetup(t,
		[]scyllatest.Response{delConn("ACTIVE"), delConn("DELETING"), apiError("083002")},
		reqAnswer("COMPLETED"),
	)

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 3)
	require.Len(t, srv.CallsTo(http.MethodGet, reqPath), 2)
}

func TestDeleteAlreadyGone(t *testing.T) {
	for _, code := range []string{"083002", "040001"} {
		t.Run(code, func(t *testing.T) {
			srv, c := delSetup(t, []scyllatest.Response{apiError(code)})

			err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

			require.NoError(t, err)
			require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
		})
	}
}

func TestDeleteGoneOnDeleteCall(t *testing.T) {
	for _, code := range []string{"083002", "040001"} {
		t.Run(code, func(t *testing.T) {
			srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE")})
			srv.Sequence(http.MethodDelete, connPath, apiError(code))

			err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

			require.NoError(t, err)
			require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
			require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
		})
	}
}

func TestDeleteReadErrorSendsNothing(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{apiError("000002")})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.ErrorContains(t, err, "cannot read connection 12 of cluster 3")
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
}

func TestDeleteRejectsOtherType(t *testing.T) {
	other := delConn("ACTIVE")
	other.Data.(map[string]any)["type"] = "AWS_TGW_ATTACHMENT"
	srv, c := delSetup(t, []scyllatest.Response{other})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.ErrorContains(t, err, "connection 12 has type AWS_TGW_ATTACHMENT")
	require.ErrorContains(t, err, "scylladbcloud_aws_private_link manages AWS_PRIVATE_LINK connections only")
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
}

func TestDeleteWaitsWhilePending(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{
		delConn("PENDING"),
		delConn("PENDING"),
		delConn("FAILED"),
		apiError("083002"),
	})

	var readsAtDelete int
	srv.Handle(http.MethodDelete, connPath, func(*http.Request, []byte) scyllatest.Response {
		readsAtDelete = len(srv.CallsTo(http.MethodGet, connPath))
		return deleted()
	})
	srv.Sequence(http.MethodGet, reqPath, reqAnswer("COMPLETED"))

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Equal(t, 3, readsAtDelete)
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
}

func TestDeletePendingAtDeadlineSendsNothing(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("PENDING")})
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

	err := privateconn.Delete(ctx, c, plKind, 3, 12)

	require.EqualError(t, err,
		"connection 12 is still being created or changed (status PENDING). "+
			"Terraform sent no delete request, because deleting it now can leave cloud resources behind. "+
			"Run the same Terraform command again when it is ACTIVE or FAILED; "+
			"contact ScyllaDB Cloud support if it stays PENDING")
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
}

func TestDeletePendingEndsAtDeadlineSendsNothing(t *testing.T) {
	for _, status := range []string{"ACTIVE", "FAILED"} {
		t.Run(status, func(t *testing.T) {
			// The last look after the deadline sees the end of the wait.
			srv, c := delSetup(t, []scyllatest.Response{delConn("PENDING"), delConn("PENDING"), delConn(status)})
			c.PollInterval = time.Hour

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

			err := privateconn.Delete(ctx, c, plKind, 3, 12)

			require.ErrorContains(t, err, "connection 12 is still being created or changed (status PENDING)")
			require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
			require.Len(t, srv.CallsTo(http.MethodGet, connPath), 3)
		})
	}
}

func TestDeletePendingUnknownStatusSendsNothing(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("PENDING"), delConn("INIT")})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.EqualError(t, err,
		"cannot tell the state of connection 12: connection is INIT. The operation may still be running. "+
			"The connection stays in state; run the same Terraform command again later, "+
			"or contact ScyllaDB Cloud support with connection ID 12")
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
}

func TestDeletePendingGoneWhileWaiting(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("PENDING"), apiError("083002")})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
}

func TestDeleteAlreadyDeletingSendsNoDelete(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("DELETING"), delConn("DELETING"), apiError("083002")})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
	require.Empty(t, srv.CallsTo(http.MethodGet, reqPath))
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 3)
}

func TestDeleteSentOnce(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE"), delConn("DELETING"), apiError("083002")})
	srv.Sequence(http.MethodDelete, connPath, scyllatest.Response{Status: http.StatusBadGateway, Error: "BAD_GATEWAY"})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Empty(t, srv.CallsTo(http.MethodGet, reqPath))
}

func TestDelete083003AfterWriteWaits(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE"), delConn("DELETING"), apiError("083002")})
	srv.Sequence(http.MethodDelete, connPath, apiError("083003"))

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Empty(t, srv.CallsTo(http.MethodGet, reqPath))
}

func TestDelete083003AfterWriteGone(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE"), apiError("083002")})
	srv.Sequence(http.MethodDelete, connPath, apiError("083003"))

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.NoError(t, err)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 2)
}

func TestDelete083003BeforeWriteRefuses(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE")})
	srv.Sequence(http.MethodDelete, connPath, apiError("083003"))

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.EqualError(t, err,
		"the API refused to delete connection 12: "+privateconn.Hint("083003")+" (API error 083003). "+
			"The connection still exists and still accepts endpoints from its allowed principals. "+
			"Run the same Terraform command again; if it is refused again, "+
			"delete the interface endpoints connected to it in your AWS account, "+
			"then contact ScyllaDB Cloud support")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 2)
}

func TestDeleteRefusedSaysStillLive(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE")})
	srv.Sequence(http.MethodDelete, connPath, apiError("000000"))

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.EqualError(t, err,
		"the API refused to delete connection 12: unknown error; "+
			"see the connection in the ScyllaDB Cloud console, "+
			"and contact ScyllaDB Cloud support with this error code (API error 000000). "+
			"The connection still exists and still accepts endpoints from its allowed principals. "+
			"Run the same Terraform command again; if it is refused again, "+
			"delete the interface endpoints connected to it in your AWS account, "+
			"then contact ScyllaDB Cloud support")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
}

func TestDeleteNotAcceptedAfterLostAnswer(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE")})
	srv.Sequence(http.MethodDelete, connPath, scyllatest.Response{Status: http.StatusBadGateway, Error: "BAD_GATEWAY"})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.EqualError(t, err,
		"the API did not confirm the delete request for connection 12, "+
			"and the connection is still ACTIVE; run the same Terraform command again")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
}

func TestDeleteNotAcceptedAndUnreadable(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE"), apiError("UNKNOWN_ERROR")})
	srv.Sequence(http.MethodDelete, connPath, scyllatest.Response{Status: http.StatusBadGateway, Error: "BAD_GATEWAY"})

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	// The read error text holds the address of the test server.
	require.ErrorContains(t, err,
		"the API did not confirm the delete request for connection 12, "+
			"and its status could not be read afterwards: Error \"\": UNKNOWN_ERROR (http status 200, method GET url ")
	require.ErrorContains(t, err, "); run the same Terraform command again")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
}

func TestDeleteRequestFailed(t *testing.T) {
	failing := connWith("DELETING", map[string]any{}, map[string]any{"code": "080024", "message": "m"})
	srv, c := delSetup(t,
		[]scyllatest.Response{delConn("ACTIVE"), failing},
		reqAnswer("FAILED"),
	)

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.EqualError(t, err,
		"the delete of connection 12 failed (request 91 ended FAILED): m (080024). "+
			"The connection still exists and may still accept endpoints; it stays in state. "+
			"Delete the interface endpoints connected to it in your AWS account, "+
			"then contact ScyllaDB Cloud support with request ID 91")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 2)
	require.Len(t, srv.CallsTo(http.MethodGet, reqPath), 1)
}

func TestDeleteTimeoutMessage(t *testing.T) {
	srv, c := delSetup(t, []scyllatest.Response{delConn("ACTIVE"), delConn("DELETING")}, reqAnswer("IN_PROGRESS"))
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(4, cancel))

	err := privateconn.Delete(ctx, c, plKind, 3, 12)

	require.EqualError(t, err,
		"timed out after 0s waiting for connection 12 to be deleted (status DELETING; request 91 IN_PROGRESS at 0%). "+
			"The connection stays in state and may still accept endpoints. "+
			"Run the same Terraform command again later; "+
			"contact ScyllaDB Cloud support with connection ID 12 and request ID 91 if it stays DELETING")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
}

func TestDeleteTimeoutMessageWithReasonAndWithoutRequest(t *testing.T) {
	failing := connWith("DELETING", map[string]any{}, map[string]any{"code": "080024", "message": "m"})
	// The connection is DELETING already, so no delete is sent and no
	// request exists.
	srv, c := delSetup(t, []scyllatest.Response{failing})
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

	err := privateconn.Delete(ctx, c, plKind, 3, 12)

	require.EqualError(t, err,
		"timed out after 0s waiting for connection 12 to be deleted (status DELETING; last reason: m (080024)). "+
			"The connection stays in state and may still accept endpoints. "+
			"Run the same Terraform command again later; "+
			"contact ScyllaDB Cloud support with connection ID 12 if it stays DELETING")
	require.Empty(t, srv.CallsTo(http.MethodDelete, connPath))
}

func TestDeleteTimeoutMessageWithUnreadRequest(t *testing.T) {
	srv, c := delSetup(t,
		[]scyllatest.Response{delConn("ACTIVE"), delConn("DELETING")},
		apiError("UNKNOWN_ERROR"),
	)
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(4, cancel))

	err := privateconn.Delete(ctx, c, plKind, 3, 12)

	require.EqualError(t, err,
		"timed out after 0s waiting for connection 12 to be deleted (status DELETING; request 91 not read). "+
			"The connection stays in state and may still accept endpoints. "+
			"Run the same Terraform command again later; "+
			"contact ScyllaDB Cloud support with connection ID 12 and request ID 91 if it stays DELETING")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
}

func TestDeleteUnclearEnd(t *testing.T) {
	srv, c := delSetup(t,
		[]scyllatest.Response{delConn("ACTIVE"), delConn("ACTIVE")},
		reqAnswer("COMPLETED"),
	)

	err := privateconn.Delete(t.Context(), c, plKind, 3, 12)

	require.EqualError(t, err,
		"cannot tell the state of connection 12: request 91 is COMPLETED, connection is ACTIVE. "+
			"The operation may still be running. "+
			"The connection stays in state; run the same Terraform command again later, "+
			"or contact ScyllaDB Cloud support with connection ID 12 and request ID 91")
	require.Len(t, srv.CallsTo(http.MethodDelete, connPath), 1)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 2)
	require.Len(t, srv.CallsTo(http.MethodGet, reqPath), 1)
}
