package privateconn_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/privateconn"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestReadClearsIDOnGone(t *testing.T) {
	for _, code := range []string{"083002", "040001"} {
		t.Run(code, func(t *testing.T) {
			srv := scyllatest.New(t)
			srv.Error(http.MethodGet, connPath, code)

			conn, err := privateconn.Read(t.Context(), srv.Client(t), plKind, 3, 12)

			require.NoError(t, err)
			require.Nil(t, conn)
			require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
		})
	}
}

func TestReadKeepsIDOnOtherErrors(t *testing.T) {
	tests := []struct {
		name  string
		reply scyllatest.Response
		calls int
	}{
		{name: "token_cannot_use_cluster", reply: apiError("000002"), calls: 1},
		{name: "uncoded", reply: apiError("UNKNOWN_ERROR"), calls: 3},
		{
			name:  "http_404_is_not_gone",
			reply: scyllatest.Response{Status: http.StatusNotFound, Error: "NOT_FOUND"},
			calls: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodGet, connPath, tt.reply)

			conn, err := privateconn.Read(t.Context(), srv.Client(t), plKind, 3, 12)

			require.ErrorContains(t, err, "cannot read connection 12 of cluster 3: ")
			require.Nil(t, conn)
			require.Len(t, srv.CallsTo(http.MethodGet, connPath), tt.calls)
		})
	}
}

func TestReadRetriesUncodedError(t *testing.T) {
	for _, first := range []scyllatest.Response{apiError("UNKNOWN_ERROR"), apiError("040003")} {
		t.Run(first.Error, func(t *testing.T) {
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodGet, connPath, first, connAnswer("ACTIVE"))

			conn, err := privateconn.Read(t.Context(), srv.Client(t), plKind, 3, 12)

			require.NoError(t, err)
			require.Equal(t, "ACTIVE", conn.Status)
			require.Len(t, srv.CallsTo(http.MethodGet, connPath), 2)
		})
	}
}

func TestReadStopsWhenContextEnds(t *testing.T) {
	srv := scyllatest.New(t)
	srv.Sequence(http.MethodGet, connPath, apiError("UNKNOWN_ERROR"))
	c := srv.Client(t)
	c.PollInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scyllatest.CancelOnResponse(c, cancelAfter(1, cancel))

	conn, err := privateconn.Read(ctx, c, plKind, 3, 12)

	require.ErrorContains(t, err, `cannot read connection 12 of cluster 3: Error "": UNKNOWN_ERROR`)
	require.Nil(t, conn)
	require.Len(t, srv.CallsTo(http.MethodGet, connPath), 1)
}

func TestReadRejectsOtherType(t *testing.T) {
	srv := scyllatest.New(t)
	// A hand-made answer of another connection type.
	srv.Reply(http.MethodGet, connPath, map[string]any{
		"id": 12, "name": "tgw", "type": "AWS_TGW_ATTACHMENT", "status": "ACTIVE",
	})

	conn, err := privateconn.Read(t.Context(), srv.Client(t), plKind, 3, 12)

	require.ErrorContains(t, err,
		"connection 12 has type AWS_TGW_ATTACHMENT; "+
			"scylladbcloud_aws_private_link manages AWS_PRIVATE_LINK connections only",
	)
	require.Nil(t, conn)
}
