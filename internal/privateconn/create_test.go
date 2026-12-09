package privateconn_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const listPath = "/account/1/cluster/3/network/vpc/connection"

func createRequest() *model.ConnectionCreate {
	return &model.ConnectionCreate{
		Name:        "pl",
		ClusterDCID: 7,
		Type:        "AWS_PRIVATE_LINK",
		Data:        model.ConnectionSettings{AllowedPrincipals: []string{"arn:aws:iam::123456789012:root"}},
	}
}

// created is a hand-made answer of the create call.
func created() scyllatest.Response {
	return scyllatest.Response{Data: map[string]any{"connectionId": 12, "id": 91}}
}

// listOf is a hand-made answer of the list call with wire keys.
func listOf(rows ...map[string]any) scyllatest.Response {
	if rows == nil {
		rows = []map[string]any{}
	}
	return scyllatest.Response{Data: map[string]any{"connections": rows}}
}

func row(id int64, name, typ string) map[string]any {
	return map[string]any{"id": id, "name": name, "type": typ, "status": "PENDING"}
}

// connWith is a hand-made connection answer with a data object and an error
// object (nil for none).
func connWith(status string, data map[string]any, errObj map[string]any) scyllatest.Response {
	var e any
	if errObj != nil {
		e = errObj
	}
	return scyllatest.Response{Data: map[string]any{
		"id": 12, "name": "pl", "type": "AWS_PRIVATE_LINK", "status": status, "data": data, "error": e,
	}}
}

// shorten sets the windows of the package for the test and restores them.
func shorten(t *testing.T) {
	t.Helper()
	lostAfter, finalPass, adoptWait := privateconn.LostAfter, privateconn.FinalPass, privateconn.AdoptWait
	t.Cleanup(func() {
		privateconn.LostAfter, privateconn.FinalPass, privateconn.AdoptWait = lostAfter, finalPass, adoptWait
	})
	privateconn.FinalPass = time.Second
	privateconn.AdoptWait = 30 * time.Millisecond
}

// idLog records what the resource saves.
type idLog struct{ ids []int64 }

func (l *idLog) save(id int64) { l.ids = append(l.ids, id) }

// setup returns a server whose list answers empty, create answers 12 and 91,
// and the connection and request routes answer as given.
func setup(t *testing.T, conns []scyllatest.Response, reqs []scyllatest.Response) (*scyllatest.Server, *scylla.Client) {
	t.Helper()
	shorten(t)
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodGet, listPath, listOf())
	srv.Sequence(http.MethodPost, listPath, created())
	srv.Sequence(http.MethodGet, connPath, conns...)
	if reqs != nil {
		srv.Sequence(http.MethodGet, reqPath, reqs...)
	}
	return srv, srv.Client(t)
}

func TestCreateSavesIDBeforeWait(t *testing.T) {
	srv, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, []scyllatest.Response{reqAnswer("COMPLETED")})

	var polls []int
	var ids []int64
	conn, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), func(id int64) {
		ids = append(ids, id)
		polls = append(polls, len(srv.CallsTo(http.MethodGet, connPath)))
	})

	require.NoError(t, err)
	require.Empty(t, warnings)
	require.Equal(t, "ACTIVE", conn.Status)
	require.Equal(t, []int64{12}, ids)
	require.Equal(t, []int{0}, polls)

	posts := srv.CallsTo(http.MethodPost, listPath)
	require.Len(t, posts, 1)
	require.JSONEq(t,
		`{"name":"pl","clusterDcId":7,"type":"AWS_PRIVATE_LINK",`+
			`"data":{"allowedPrincipals":["arn:aws:iam::123456789012:root"]}}`,
		string(posts[0].Body),
	)
}

func TestCreateRequestFailedButActiveTaints(t *testing.T) {
	_, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, []scyllatest.Response{reqAnswer("FAILED")})

	var log idLog
	conn, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.EqualError(t, err,
		"connection 12 is ACTIVE, but its create request 91 ended FAILED, so the connection may not work. "+
			"Terraform keeps it as tainted: the next apply deletes it "+
			"and creates a new connection with a new service_name. "+
			`To keep it, run "terraform untaint" on this resource, `+
			"or contact ScyllaDB Cloud support with connection ID 12 and request ID 91")
	require.Empty(t, warnings)
	require.Equal(t, "ACTIVE", conn.Status)
	require.Equal(t, []int64{12}, log.ids)
}

func TestCreateFailedKeepsID(t *testing.T) {
	tests := []struct {
		name   string
		errObj map[string]any
		want   string
	}{
		{
			name:   "reason",
			errObj: map[string]any{"code": "080024", "message": "m"},
			want:   "FAILED: m (080024) (request 91 ended FAILED)",
		},
		{name: "no_reason", want: "FAILED: the service gave no reason"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := setup(t,
				[]scyllatest.Response{connWith("FAILED", map[string]any{}, tt.errObj)},
				[]scyllatest.Response{reqAnswer("FAILED")},
			)

			var log idLog
			conn, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

			require.ErrorContains(t, err, "connection 12 was created but is FAILED")
			require.ErrorContains(t, err, tt.want)
			require.ErrorContains(t, err, "tainted")
			require.Equal(t, []int64{12}, log.ids)
			require.Equal(t, "FAILED", conn.Status)
		})
	}
}

func TestCreateAdoptedFailed(t *testing.T) {
	srv, c := setup(t, []scyllatest.Response{connWith("FAILED", map[string]any{}, nil)}, nil)
	srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))
	srv.Sequence(http.MethodGet, listPath, listOf(), listOf(row(12, "pl", "AWS_PRIVATE_LINK")))

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.EqualError(t, err,
		"connection 12 was created but is FAILED: "+
			"the service gave no reason; see the connection in the ScyllaDB Cloud console. "+
			"Terraform keeps it as tainted: the next apply deletes it "+
			"and creates a new connection with a new service_name")
	require.Equal(t, []int64{12}, log.ids)
}

func TestCreateGoneDuringWaitClearsID(t *testing.T) {
	_, c := setup(t,
		[]scyllatest.Response{connAnswer("PENDING"), apiError("083002")},
		[]scyllatest.Response{reqAnswer("IN_PROGRESS")},
	)

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err, "connection 12 was deleted outside Terraform while it was being created")
	require.Equal(t, []int64{12, 0}, log.ids)
}

func TestCreateDeletingDuringWait(t *testing.T) {
	_, c := setup(t, []scyllatest.Response{connAnswer("DELETING")}, []scyllatest.Response{reqAnswer("IN_PROGRESS")})

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err, "connection 12 is being deleted by another operation")
	require.Equal(t, []int64{12}, log.ids)
}

func TestCreateTimeoutKeepsIDAndExplains(t *testing.T) {
	_, c := setup(t, []scyllatest.Response{connAnswer("PENDING")}, []scyllatest.Response{reqAnswer("IN_PROGRESS")})
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(4, cancel))

	var log idLog
	conn, _, err := privateconn.Create(ctx, c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err,
		"timed out after 0s waiting for connection 12 (status PENDING; request 91 IN_PROGRESS at 0%)",
	)
	require.ErrorContains(t, err, "tainted")
	require.ErrorContains(t, err, "terraform untaint")
	require.ErrorContains(t, err, "timeouts")
	require.Equal(t, []int64{12}, log.ids)
	require.Equal(t, "PENDING", conn.Status)
}

func TestCreateUnclearEnd(t *testing.T) {
	tests := []struct {
		name  string
		conn  scyllatest.Response
		req   scyllatest.Response
		saw   string
		nconn bool // the connection was read
	}{
		{name: "lost", conn: apiError("000002"), req: reqAnswer("IN_PROGRESS"), saw: "last API error"},
		{
			name:  "request_dead",
			conn:  connAnswer("PENDING"),
			req:   reqAnswer("FAILED"),
			saw:   "request 91 is FAILED, connection is PENDING",
			nconn: true,
		},
		{
			name:  "request_unread",
			conn:  connAnswer("PENDING"),
			req:   apiError("000002"),
			saw:   "last API error",
			nconn: true,
		},
		{
			name:  "no_status",
			conn:  connAnswer(""),
			req:   reqAnswer("IN_PROGRESS"),
			saw:   "request 91 is IN_PROGRESS, connection has no status",
			nconn: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := setup(t, []scyllatest.Response{tt.conn}, []scyllatest.Response{tt.req})

			var log idLog
			conn, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

			require.ErrorContains(t, err, "cannot tell the state of connection 12")
			require.ErrorContains(t, err, tt.saw)
			require.ErrorContains(t, err, "connection ID 12 and request ID 91")
			require.Equal(t, []int64{12}, log.ids)
			require.Equal(t, tt.nconn, conn != nil)
		})
	}
}

func TestCreateUndecidedSaysTainted(t *testing.T) {
	_, c := setup(t, []scyllatest.Response{connAnswer("INIT")}, []scyllatest.Response{reqAnswer("IN_PROGRESS")})

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.EqualError(t, err,
		"cannot tell the state of connection 12: request 91 is IN_PROGRESS, connection is INIT. "+
			"The operation may still be running. "+
			"Terraform keeps it as tainted: the next apply deletes it and creates a new connection; "+
			`to keep it once it is ACTIVE, run "terraform untaint" on this resource, `+
			"or contact ScyllaDB Cloud support with connection ID 12 and request ID 91")
}

func TestCreateCodedErrorHasNoImportHint(t *testing.T) {
	for _, code := range []string{"080022", "080005", "080019", "000000"} {
		t.Run(code, func(t *testing.T) {
			srv, c := setup(t, nil, nil)
			srv.Sequence(http.MethodPost, listPath, apiError(code))

			var log idLog
			conn, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

			require.ErrorContains(t, err,
				`connection "pl" was not created: `+privateconn.Hint(code)+" (API error "+code+")",
			)
			require.NotContains(t, err.Error(), "import")
			require.Nil(t, conn)
			require.Empty(t, log.ids)
			require.Len(t, srv.CallsTo(http.MethodGet, listPath), 1)
		})
	}
}

func TestCreateUnansweredAdoptsNewConnection(t *testing.T) {
	tests := []struct {
		name string
		post scyllatest.Response
	}{
		{name: "unknown_error_at_200", post: scyllatest.Response{Status: http.StatusOK, Error: "UNKNOWN_ERROR"}},
		{name: "http_502", post: scyllatest.Response{Status: http.StatusBadGateway, Error: "BAD_GATEWAY"}},
		// The answer is hand-made: a create answer without the connection ID.
		{name: "answer_without_connection_id", post: scyllatest.Response{Data: map[string]any{"id": 91}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, nil)
			srv.Sequence(http.MethodPost, listPath, tt.post)
			srv.Sequence(http.MethodGet, listPath, listOf(), listOf(row(12, "pl", "AWS_PRIVATE_LINK")))

			var log idLog
			conn, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

			require.NoError(t, err)
			require.Equal(t, "ACTIVE", conn.Status)
			require.Equal(t, []int64{12}, log.ids)
			require.Equal(t, []string{
				`the API did not confirm the create request, ` +
					`but connection 12 named "pl" appeared in cluster 3; Terraform adopted it.`,
			}, warnings)
			require.Len(t, srv.CallsTo(http.MethodPost, listPath), 1)
			require.Empty(t, srv.CallsTo(http.MethodGet, reqPath))
		})
	}
}

func TestCreateUnansweredNothingVisible(t *testing.T) {
	srv, c := setup(t, nil, nil)
	srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err,
		`the API did not confirm the create request for connection "pl", `+
			`and no new connection with that name is visible in cluster 3`,
	)
	require.ErrorContains(t, err, "import it (terraform import with the ID 3/<connection id>)")
	require.Empty(t, log.ids)
}

func TestCreateUnansweredLastLookFailed(t *testing.T) {
	srv, c := setup(t, nil, nil)
	srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))
	srv.Sequence(http.MethodGet, listPath, listOf(), apiError("UNKNOWN_ERROR"))

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err, "the connections of cluster 3 could not be listed")
	require.Empty(t, log.ids)
}

func TestCreateUnansweredWaitsForLateConnection(t *testing.T) {
	srv, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, nil)
	srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))
	srv.Sequence(http.MethodGet, listPath,
		listOf(),
		listOf(),
		apiError("UNKNOWN_ERROR"),
		listOf(row(12, "pl", "AWS_PRIVATE_LINK")),
	)
	privateconn.AdoptWait = 5 * time.Second

	var log idLog
	_, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "connection 12 named")
	require.Equal(t, []int64{12}, log.ids)
	require.Len(t, srv.CallsTo(http.MethodGet, listPath), 4)
}

func TestCreateUnansweredAtDeadline(t *testing.T) {
	t.Run("last_look_adopts", func(t *testing.T) {
		srv, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, nil)
		srv.Sequence(http.MethodPost, listPath, scyllatest.Response{
			Status: http.StatusBadGateway,
			Error:  "BAD_GATEWAY",
		})
		srv.Sequence(http.MethodGet, listPath, listOf(), listOf(row(12, "pl", "AWS_PRIVATE_LINK")))
		privateconn.AdoptWait = time.Hour
		c.PollInterval = time.Hour

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

		var log idLog
		conn, warnings, err := privateconn.Create(ctx, c, plKind, 3, createRequest(), log.save)

		require.NoError(t, err)
		require.Equal(t, "ACTIVE", conn.Status)
		require.Len(t, warnings, 1)
		require.Equal(t, []int64{12}, log.ids)
	})

	t.Run("none_ends_at_once", func(t *testing.T) {
		srv, c := setup(t, nil, nil)
		srv.Sequence(http.MethodPost, listPath, scyllatest.Response{
			Status: http.StatusBadGateway,
			Error:  "BAD_GATEWAY",
		})
		privateconn.AdoptWait = time.Hour
		c.PollInterval = time.Hour

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		scyllatest.CancelOnResponse(c, cancelAfter(2, cancel))

		var log idLog
		_, _, err := privateconn.Create(ctx, c, plKind, 3, createRequest(), log.save)

		require.ErrorContains(t, err, "no new connection with that name is visible in cluster 3")
		require.Empty(t, log.ids)
		require.Len(t, srv.CallsTo(http.MethodGet, listPath), 2)
	})
}

func TestCreate080020LooksForConnection(t *testing.T) {
	t.Run("adopts_one_new_connection", func(t *testing.T) {
		srv, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, nil)
		srv.Sequence(http.MethodPost, listPath, apiError("080020"))
		srv.Sequence(http.MethodGet, listPath, listOf(), listOf(row(12, "pl", "AWS_PRIVATE_LINK")))

		var log idLog
		_, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

		require.NoError(t, err)
		require.Len(t, warnings, 1)
		require.Equal(t, []int64{12}, log.ids)
	})

	t.Run("no_new_connection_is_the_refusal", func(t *testing.T) {
		srv, c := setup(t, nil, nil)
		srv.Sequence(http.MethodPost, listPath, apiError("080020"))

		var log idLog
		_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

		require.ErrorContains(t, err,
			`connection "pl" was not created: `+privateconn.Hint("080020")+" (API error 080020)",
		)
		require.Empty(t, log.ids)
		require.Len(t, srv.CallsTo(http.MethodGet, listPath), 2)
	})

	t.Run("failed_look_is_unclear", func(t *testing.T) {
		srv, c := setup(t, nil, nil)
		srv.Sequence(http.MethodPost, listPath, apiError("080020"))
		srv.Sequence(http.MethodGet, listPath, listOf(), apiError("UNKNOWN_ERROR"))

		var log idLog
		_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

		require.ErrorContains(t, err, "the connections of cluster 3 could not be listed")
		require.Empty(t, log.ids)
	})
}

func TestCreateUnansweredTwoCandidates(t *testing.T) {
	srv, c := setup(t, nil, nil)
	srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))
	srv.Sequence(http.MethodGet, listPath, listOf(),
		listOf(row(13, "pl", "AWS_PRIVATE_LINK"), row(12, "pl", "AWS_PRIVATE_LINK")),
	)

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err, "several new connections with that name appeared: 12, 13")
	require.Empty(t, log.ids)
}

func TestCreateUnansweredIgnoresOtherTypeAndName(t *testing.T) {
	srv, c := setup(t, nil, nil)
	srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))
	srv.Sequence(http.MethodGet, listPath,
		listOf(row(5, "pl", "AWS_PRIVATE_LINK")),
		listOf(
			row(5, "pl", "AWS_PRIVATE_LINK"),
			row(6, "pl", "AWS_TGW_ATTACHMENT"),
			row(7, "other", "AWS_PRIVATE_LINK"),
		),
	)

	var log idLog
	_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

	require.ErrorContains(t, err, "no new connection with that name is visible in cluster 3")
	require.Empty(t, log.ids)
}

func TestCreateListErrorStillCreates(t *testing.T) {
	t.Run("clear_answer_creates", func(t *testing.T) {
		srv, c := setup(t, []scyllatest.Response{connAnswer("ACTIVE")}, []scyllatest.Response{reqAnswer("COMPLETED")})
		srv.Sequence(http.MethodGet, listPath, apiError("UNKNOWN_ERROR"))

		var log idLog
		_, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

		require.NoError(t, err)
		require.Empty(t, warnings)
		require.Equal(t, []int64{12}, log.ids)
		require.Len(t, srv.CallsTo(http.MethodPost, listPath), 1)
	})

	t.Run("unclear_answer_is_not_adopted", func(t *testing.T) {
		srv, c := setup(t, nil, nil)
		srv.Sequence(http.MethodGet, listPath, apiError("UNKNOWN_ERROR"))
		srv.Sequence(http.MethodPost, listPath, apiError("UNKNOWN_ERROR"))

		var log idLog
		_, _, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), log.save)

		require.ErrorContains(t, err, "the connections of cluster 3 could not be listed")
		require.Empty(t, log.ids)
		require.Len(t, srv.CallsTo(http.MethodPost, listPath), 1)
		require.Len(t, srv.CallsTo(http.MethodGet, listPath), 1)
	})
}

func TestCreateWarnsWithoutProxyProtocol(t *testing.T) {
	tests := []struct {
		name string
		data map[string]any
		warn bool
	}{
		{name: "false", data: map[string]any{"proxyProtocolV2": false}, warn: true},
		{name: "true", data: map[string]any{"proxyProtocolV2": true}},
		{name: "absent", data: map[string]any{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := setup(t,
				[]scyllatest.Response{connWith("ACTIVE", tt.data, nil)},
				[]scyllatest.Response{reqAnswer("COMPLETED")},
			)

			_, warnings, err := privateconn.Create(t.Context(), c, plKind, 3, createRequest(), func(int64) {})

			require.NoError(t, err)
			if !tt.warn {
				require.Empty(t, warnings)
				return
			}
			require.Len(t, warnings, 1)
			require.Contains(t, warnings[0], "connection 12 was created without Proxy Protocol v2")
		})
	}
}
