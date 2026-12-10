package privateconn_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const (
	principalA = "arn:aws:iam::123456789012:root"
	principalB = "arn:aws:iam::123456789012:role/b"
	principalC = "arn:aws:iam::123456789012:role/c"
)

// patched is a hand-made answer of the update call.
func patched() scyllatest.Response {
	return scyllatest.Response{Data: map[string]any{"id": 91}}
}

// updConn is a hand-made connection answer with wire keys.
func updConn(status, name, serviceName string, principals ...string) scyllatest.Response {
	data := map[string]any{"allowedPrincipals": principals}
	if serviceName != "" {
		data["serviceName"] = serviceName
	}

	return scyllatest.Response{Data: map[string]any{
		"id": 12, "name": name, "type": "AWS_PRIVATE_LINK", "status": status, "data": data,
	}}
}

// updSetup returns a server whose connection route answers conns in turn (the
// first one is the answer of Read), whose request route answers reqs when
// given, and whose update answers request 91.
func updSetup(
	t *testing.T,
	conns []scyllatest.Response,
	reqs ...scyllatest.Response,
) (*scyllatest.Server, *scylla.Client) {
	t.Helper()
	shorten(t)
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodGet, connPath, conns...)
	srv.Sequence(http.MethodPatch, connPath, patched())
	if len(reqs) > 0 {
		srv.Sequence(http.MethodGet, reqPath, reqs...)
	}
	return srv, srv.Client(t)
}

// desired wants name and exactly these principals.
func desired(name string, principals ...string) privateconn.Desired {
	return privateconn.Desired{
		Name: name,
		Data: model.ConnectionSettings{AllowedPrincipals: principals},
		DataInSync: func(d model.ConnectionData) bool {
			return len(d.AllowedPrincipals) == len(principals) &&
				len(removed(d.AllowedPrincipals, principals)) == 0
		},
		Removed: func(d model.ConnectionData) []string { return removed(d.AllowedPrincipals, principals) },
	}
}

func removed(have, want []string) []string {
	var out []string
	for _, p := range have {
		if !slices.Contains(want, p) {
			out = append(out, p)
		}
	}
	return out
}

func TestUpdateSendsOnePatchWithDesiredState(t *testing.T) {
	srv, c := updSetup(t,
		[]scyllatest.Response{
			updConn("ACTIVE", "pl", "svc", principalA),
			updConn("ACTIVE", "n2", "svc", principalA),
		},
		reqAnswer("COMPLETED"),
	)

	conn, warnings, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.NoError(t, err)
	require.Empty(t, warnings)
	require.Equal(t, "n2", conn.Name)

	patches := srv.CallsTo(http.MethodPatch, connPath)
	require.Len(t, patches, 1)
	require.JSONEq(t, `{"name":"n2","data":{"allowedPrincipals":["arn:aws:iam::123456789012:root"]}}`,
		string(patches[0].Body))
}

func TestUpdateActiveInSyncSendsNothing(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA)})

	conn, warnings, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("pl", principalA))

	require.NoError(t, err)
	require.Empty(t, warnings)
	require.Equal(t, "ACTIVE", conn.Status)
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
}

func TestUpdateRepairsFailedConnection(t *testing.T) {
	tests := []struct {
		name  string
		conns []scyllatest.Response
		reqs  []scyllatest.Response
		want  privateconn.Desired
		body  string
	}{
		{
			name: "echo",
			conns: []scyllatest.Response{
				updConn("FAILED", "pl", "svc", principalA),
				updConn("FAILED", "pl", "svc", principalA),
				updConn("ACTIVE", "pl", "svc", principalA),
			},
			reqs: []scyllatest.Response{reqAnswer("IN_PROGRESS"), reqAnswer("COMPLETED")},
			want: desired("pl", principalA),
			body: `{"name":"pl","data":{"allowedPrincipals":["arn:aws:iam::123456789012:root"]}}`,
		},
		{
			name: "principal_change",
			conns: []scyllatest.Response{
				updConn("FAILED", "pl", "svc", principalA),
				updConn("ACTIVE", "pl", "svc", principalA, principalB),
			},
			reqs: []scyllatest.Response{reqAnswer("COMPLETED")},
			want: desired("pl", principalA, principalB),
			body: `{"name":"pl","data":{"allowedPrincipals":` +
				`["arn:aws:iam::123456789012:root","arn:aws:iam::123456789012:role/b"]}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := updSetup(t, tt.conns, tt.reqs...)

			conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, tt.want)

			require.NoError(t, err)
			require.Equal(t, "ACTIVE", conn.Status)

			patches := srv.CallsTo(http.MethodPatch, connPath)
			require.Len(t, patches, 1)
			require.JSONEq(t, tt.body, string(patches[0].Body))
		})
	}
}

func TestUpdateNeverProvisionedReturnsReplace(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{updConn("FAILED", "pl", "", principalA)})

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "connection 12 is FAILED and never finished its creation")
	require.ErrorContains(t, err, "terraform apply -replace")
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.NotNil(t, conn)
	require.Equal(t, "FAILED", conn.Status)
}

func TestUpdateWaitsForPendingBeforePatch(t *testing.T) {
	srv, c := updSetup(t,
		[]scyllatest.Response{
			updConn("PENDING", "pl", "svc", principalA),
			updConn("PENDING", "pl", "svc", principalA),
			updConn("ACTIVE", "pl", "svc", principalA),
			updConn("ACTIVE", "n2", "svc", principalA),
		},
		reqAnswer("COMPLETED"),
	)

	var readsAtPatch int
	srv.Handle(http.MethodPatch, connPath, func(*http.Request, []byte) scyllatest.Response {
		readsAtPatch = len(srv.CallsTo(http.MethodGet, connPath))
		return patched()
	})

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.NoError(t, err)
	require.Equal(t, "n2", conn.Name)
	require.Equal(t, 3, readsAtPatch)
	require.Len(t, srv.CallsTo(http.MethodPatch, connPath), 1)
}

func TestUpdatePendingTimeoutSendsNothing(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{updConn("PENDING", "pl", "svc", principalA)})
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

	conn, _, err := privateconn.Update(ctx, c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "timed out after 0s waiting for connection 12 (status PENDING)")
	require.ErrorContains(t, err, "Run terraform apply again")
	require.NotContains(t, err.Error(), "request")
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.NotNil(t, conn)
	require.Equal(t, "PENDING", conn.Status)
}

func TestUpdatePendingEndsAtDeadlineSendsNothing(t *testing.T) {
	// The last look after the deadline sees ACTIVE with another name, so the
	// connection is not in sync.
	srv, c := updSetup(t, []scyllatest.Response{
		updConn("PENDING", "pl", "svc", principalA),
		updConn("PENDING", "pl", "svc", principalA),
		updConn("ACTIVE", "other", "svc", principalA),
	})
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

	conn, _, err := privateconn.Update(ctx, c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "waiting for connection 12 (status ACTIVE)")
	require.ErrorContains(t, err, "Run terraform apply again")
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.NotNil(t, conn)
}

func TestUpdateFailsWhenDeleting(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{updConn("DELETING", "pl", "svc", principalA)})

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "connection 12 is being deleted by another operation")
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.Equal(t, "DELETING", conn.Status)
}

func TestUpdateUnclearStateSendsNothing(t *testing.T) {
	tests := []struct {
		name  string
		conns []scyllatest.Response
		saw   string
		// status of the returned connection; empty wants none
		status string
	}{
		{
			name:   "unknown_status",
			conns:  []scyllatest.Response{updConn("INIT", "pl", "svc", principalA)},
			saw:    "connection is INIT",
			status: "INIT",
		},
		{
			name:  "pending_wait_lost",
			conns: []scyllatest.Response{updConn("PENDING", "pl", "svc", principalA), apiError("000002")},
			saw:   `last API error: Error "000002"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := updSetup(t, tt.conns)

			conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

			require.ErrorContains(t, err, "cannot tell the state of connection 12: "+tt.saw)
			require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
			if tt.status == "" {
				require.Nil(t, conn)
				return
			}
			require.Equal(t, tt.status, conn.Status)
		})
	}
}

func TestUpdateGoneKeepsID(t *testing.T) {
	gone := apiError("083002")
	tests := []struct {
		name  string
		conns []scyllatest.Response
		patch scyllatest.Response
	}{
		{name: "on_read", conns: []scyllatest.Response{gone}, patch: patched()},
		{
			name: "while_waiting",
			conns: []scyllatest.Response{
				updConn("PENDING", "pl", "svc", principalA), gone,
			},
			patch: patched(),
		},
		{
			name:  "on_patch",
			conns: []scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA)},
			patch: gone,
		},
		{
			name: "after_patch",
			conns: []scyllatest.Response{
				updConn("ACTIVE", "pl", "svc", principalA), gone,
			},
			patch: patched(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := updSetup(t, tt.conns, reqAnswer("IN_PROGRESS"))
			srv.Sequence(http.MethodPatch, connPath, tt.patch)

			conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

			require.ErrorContains(t, err, "connection 12 no longer exists (deleted outside Terraform)")
			require.ErrorContains(t, err, "run terraform apply again to create a new one")
			require.Nil(t, conn)
		})
	}
}

func TestUpdateRejectsOtherType(t *testing.T) {
	other := updConn("ACTIVE", "pl", "svc", principalA)
	other.Data.(map[string]any)["type"] = "AWS_TGW_ATTACHMENT"
	srv, c := updSetup(t, []scyllatest.Response{other})

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "connection 12 has type AWS_TGW_ATTACHMENT")
	require.Nil(t, conn)
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
}

func TestUpdateRequestFailedConnectionActive(t *testing.T) {
	_, c := updSetup(t,
		[]scyllatest.Response{
			updConn("ACTIVE", "pl", "svc", principalA),
			updConn("ACTIVE", "pl", "svc", principalA),
		},
		reqAnswer("FAILED"),
	)

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err,
		"the change to connection 12 was not applied: request 91 ended FAILED. "+
			"The connection is still ACTIVE with its earlier settings")
	require.Equal(t, "ACTIVE", conn.Status)
}

func TestUpdateWaitEnds(t *testing.T) {
	tests := []struct {
		name string
		conn scyllatest.Response
		req  scyllatest.Response
		want string
	}{
		{
			name: "deleting",
			conn: updConn("DELETING", "pl", "svc", principalA),
			req:  reqAnswer("IN_PROGRESS"),
			want: "connection 12 is being deleted by another operation",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := updSetup(t, []scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA), tt.conn}, tt.req)

			_, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestUpdateTimeoutAfterPatch(t *testing.T) {
	_, c := updSetup(t,
		[]scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA), updConn("PENDING", "pl", "svc", principalA)},
		reqAnswer("IN_PROGRESS"),
	)
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(4, cancel))

	conn, _, err := privateconn.Update(ctx, c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err,
		"timed out after 0s waiting for connection 12 (status PENDING; request 91 IN_PROGRESS at 0%)")
	require.ErrorContains(t, err, "state shows what the API reports now")
	require.Equal(t, "PENDING", conn.Status)
}

func TestUpdateErrorRefreshesStateFromAPI(t *testing.T) {
	_, c := updSetup(t,
		[]scyllatest.Response{
			updConn("ACTIVE", "pl", "svc", principalA),
			updConn("FAILED", "during-wait", "svc", principalA),
			updConn("FAILED", "fresh", "svc", principalA),
		},
		reqAnswer("FAILED"),
	)

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "the update of connection 12 failed")
	require.Equal(t, "FAILED", conn.Status)
	require.Equal(t, "fresh", conn.Name)
}

func TestUpdateReadErrorSendsNothing(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{apiError("000002")})

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err, "cannot read connection 12 of cluster 3")
	require.Empty(t, srv.CallsTo(http.MethodPatch, connPath))
	require.Nil(t, conn)
}

func TestUpdatePatchSentOnce(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{
		updConn("ACTIVE", "pl", "svc", principalA),
		updConn("ACTIVE", "applied", "svc", principalA),
	})
	srv.Sequence(http.MethodPatch, connPath, scyllatest.Response{Status: http.StatusBadGateway, Error: "BAD_GATEWAY"})

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.ErrorContains(t, err,
		"the API did not confirm the update request for connection 12; it may have been accepted. "+
			"State shows what the API reports now; run terraform apply again")
	require.Len(t, srv.CallsTo(http.MethodPatch, connPath), 1)
	require.Equal(t, "applied", conn.Name)
}

func TestUpdate085015MayHaveBeenAccepted(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{
		updConn("ACTIVE", "pl", "svc", principalA),
		updConn("PENDING", "fresh", "svc", principalA),
	})
	srv.Sequence(http.MethodPatch, connPath, apiError("085015"))

	conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.EqualError(t, err,
		"the API did not confirm the update request for connection 12; it may have been accepted "+
			"(API error 085015: "+privateconn.Hint("085015")+"). "+
			"State shows what the API reports now; run terraform apply again")
	require.Len(t, srv.CallsTo(http.MethodPatch, connPath), 1)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 2)
	require.Equal(t, "fresh", conn.Name)
	require.Empty(t, srv.CallsTo(http.MethodGet, reqPath))
}

func TestUpdateRefusedCodes(t *testing.T) {
	for _, code := range []string{"085027", "085036", "085018", "085011"} {
		t.Run(code, func(t *testing.T) {
			srv, c := updSetup(t, []scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA)})
			srv.Sequence(http.MethodPatch, connPath, apiError(code))

			conn, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

			require.EqualError(t, err,
				"the update of connection 12 was refused: "+privateconn.Hint(code)+" (API error "+code+")")
			require.Len(t, srv.CallsTo(http.MethodPatch, connPath), 1)
			require.Equal(t, "ACTIVE", conn.Status)
		})
	}
}

func TestUpdateRefused000000IsNeutral(t *testing.T) {
	srv, c := updSetup(t, []scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA)})
	srv.Sequence(http.MethodPatch, connPath, apiError("000000"))

	_, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.EqualError(t, err,
		"the update of connection 12 was refused: unknown error; "+
			"see the connection in the ScyllaDB Cloud console, "+
			"and contact ScyllaDB Cloud support with this error code (API error 000000)")
}

func TestUpdateUndecidedKeepsApplyAgainText(t *testing.T) {
	_, c := updSetup(t,
		[]scyllatest.Response{updConn("ACTIVE", "pl", "svc", principalA), updConn("INIT", "pl", "svc", principalA)},
		reqAnswer("IN_PROGRESS"),
	)

	_, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("n2", principalA))

	require.EqualError(t, err,
		"cannot tell the state of connection 12: request 91 is IN_PROGRESS, connection is INIT. "+
			"The operation may still be running. "+
			"The connection stays in state; apply again later, "+
			"or contact ScyllaDB Cloud support with connection ID 12 and request ID 91")
}

// warnRemovedB is the warning about removed principals for principalB.
const warnRemovedB = "allowed_principals no longer lists " + principalB + ". " +
	"Endpoints they already connected stay connected: removing a principal only stops new endpoints, " +
	"and AWS rejects endpoint connections per owner account only. " +
	"To cut an existing endpoint, delete it in its AWS account, " +
	`or replace this connection ("terraform apply -replace" on this resource), ` +
	"which gives it a new service_name."

func TestUpdateReturnsWarningWithErrorAfterPatch(t *testing.T) {
	both := func(status string) scyllatest.Response { return updConn(status, "pl", "svc", principalA, principalB) }

	tests := []struct {
		name  string
		conns []scyllatest.Response
		reqs  []scyllatest.Response
		patch *scyllatest.Response
		slow  bool
		err   string
	}{
		{
			name:  "timeout_after_patch",
			conns: []scyllatest.Response{both("ACTIVE"), both("PENDING")},
			reqs:  []scyllatest.Response{reqAnswer("IN_PROGRESS")},
			slow:  true,
			err:   "timed out after 0s waiting for connection 12",
		},
		{
			name:  "unconfirmed_patch",
			conns: []scyllatest.Response{both("ACTIVE"), both("ACTIVE")},
			patch: &scyllatest.Response{Status: http.StatusBadGateway, Error: "BAD_GATEWAY"},
			err:   "the API did not confirm the update request for connection 12",
		},
		{
			name:  "state_unknown",
			conns: []scyllatest.Response{both("ACTIVE"), both("INIT")},
			reqs:  []scyllatest.Response{apiError("000002")},
			err:   "contact ScyllaDB Cloud support with connection ID 12 and request ID 91",
		},
		{
			name:  "failed",
			conns: []scyllatest.Response{both("ACTIVE"), updConn("FAILED", "pl", "svc", principalA)},
			reqs:  []scyllatest.Response{reqAnswer("FAILED")},
			err: "the update of connection 12 failed: the service gave no reason; " +
				"see the connection in the ScyllaDB Cloud console (request 91). " +
				"The connection is FAILED; the next apply repairs it",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := updSetup(t, tt.conns, tt.reqs...)
			if tt.patch != nil {
				srv.Sequence(http.MethodPatch, connPath, *tt.patch)
			}

			ctx := t.Context()
			if tt.slow {
				c.PollInterval = time.Hour

				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				scyllatest.CancelOnResponse(c, cancelAfter(4, cancel))
			}

			conn, warnings, err := privateconn.Update(ctx, c, plKind, 3, 12, desired("pl2", principalA))

			require.ErrorContains(t, err, tt.err)
			require.Equal(t, []string{warnRemovedB}, warnings)
			require.NotNil(t, conn)
			require.Len(t, srv.CallsTo(http.MethodPatch, connPath), 1)
		})
	}
}

func TestUpdateReturnsNoWarningWithOtherErrors(t *testing.T) {
	both := func(status string) scyllatest.Response { return updConn(status, "pl", "svc", principalA, principalB) }

	tests := []struct {
		name  string
		conns []scyllatest.Response
		reqs  []scyllatest.Response
		patch *scyllatest.Response
	}{
		{
			name:  "refused",
			conns: []scyllatest.Response{both("ACTIVE")},
			patch: &scyllatest.Response{Status: http.StatusOK, Error: "085036"},
		},
		{
			name:  "not_applied",
			conns: []scyllatest.Response{both("ACTIVE"), both("ACTIVE")},
			reqs:  []scyllatest.Response{reqAnswer("CANCELLED")},
		},
		{
			name:  "never_provisioned_before_patch",
			conns: []scyllatest.Response{updConn("FAILED", "pl", "", principalA, principalB)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := updSetup(t, tt.conns, tt.reqs...)
			if tt.patch != nil {
				srv.Sequence(http.MethodPatch, connPath, *tt.patch)
			}

			_, warnings, err := privateconn.Update(t.Context(), c, plKind, 3, 12, desired("pl2", principalA))

			require.Error(t, err)
			require.Empty(t, warnings)
		})
	}
}

func TestUpdateWarnsOnPrincipalRemoval(t *testing.T) {
	tests := []struct {
		name string
		want privateconn.Desired
		warn []string
	}{
		{
			name: "removed",
			want: desired("pl2", principalA),
			warn: []string{warnRemovedB},
		},
		{name: "added", want: desired("pl2", principalA, principalB, principalC)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := updSetup(t,
				[]scyllatest.Response{
					updConn("ACTIVE", "pl", "svc", principalA, principalB),
					updConn("ACTIVE", "pl2", "svc", principalA),
				},
				reqAnswer("COMPLETED"),
			)

			conn, warnings, err := privateconn.Update(t.Context(), c, plKind, 3, 12, tt.want)

			require.NoError(t, err)
			require.Equal(t, tt.warn, warnings)
			require.Equal(t, "pl2", conn.Name)
		})
	}
}

func TestUpdateFailedSaysOldAccessMayApply(t *testing.T) {
	failed := connWith("FAILED", map[string]any{
		"allowedPrincipals": []string{principalA},
		"serviceName":       "svc",
	}, map[string]any{"code": "080024", "message": "m"})

	const end = "the update of connection 12 failed: m (080024) (request 91). " +
		"The connection is FAILED; the next apply repairs it. " +
		"Until the repair succeeds, AWS may still use the allowed_principals of an earlier apply"

	tests := []struct {
		name   string
		before scyllatest.Response
		want   privateconn.Desired
	}{
		{
			name:   "removal",
			before: updConn("ACTIVE", "pl", "svc", principalA, principalB),
			want:   desired("pl", principalA),
		},
		{
			name:   "rename_of_failed",
			before: updConn("FAILED", "x", "svc", principalA),
			want:   desired("pl", principalA),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := updSetup(t, []scyllatest.Response{tt.before, failed}, reqAnswer("FAILED"))

			_, _, err := privateconn.Update(t.Context(), c, plKind, 3, 12, tt.want)

			require.EqualError(t, err, end)
		})
	}
}
