package privateconn

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// Update changes connection connID to the state in want. It waits while the
// connection is PENDING, sends nothing while it is DELETING, and sends one
// update that carries the whole desired state, so that an update that
// failed earlier is repaired by the same call. Nothing is sent when the
// connection is ACTIVE and already matches.
//
// It returns the last connection it read, also with an error. After an
// error, that is a fresh read, or nil when the read fails. It is nil too
// when the connection is gone or has another type.
//
// With an error, it returns the warning about removed principals only when
// the update may have been applied in full or in part: after a timeout, an
// unconfirmed update call, a failed update or an unclear state.
//
// Accepted limit: renaming a FAILED connection without changing its
// principals leaves it FAILED, and the next apply repairs it.
func Update(
	ctx context.Context,
	c *scylla.Client,
	k Kind,
	clusterID, connID int64,
	want Desired,
) (*model.Connection, []string, error) {
	u := &updater{c: c, clusterID: clusterID, connID: connID, start: time.Now()}

	conn, err := Read(ctx, c, k, clusterID, connID)
	var wrongType *wrongTypeError
	switch {
	case errors.As(err, &wrongType):
		return nil, nil, err
	case err != nil:
		return u.fail(ctx, err)
	case conn == nil:
		return nil, nil, errE20(connID)
	}

	if strings.EqualFold(conn.Status, "PENDING") {
		r := Settle(ctx, c, clusterID, connID, 0, OpUpdate)
		switch r.End {
		case EndGone:
			return nil, nil, errE20(connID)
		case EndTimeout:
			return u.fail(ctx, errE21(connID, u.start, r))
		case EndLost, EndUnknownStatus:
			return u.fail(ctx, errE07(OpUpdate, connID, r))
		}

		conn = r.Conn
	}

	switch strings.ToUpper(conn.Status) {
	case "ACTIVE":
	case "FAILED":
		// A connection without a service name never finished its creation;
		// it is replaced, not repaired in place.
		if conn.Data.ServiceName == "" {
			return u.fail(ctx, errE22(connID))
		}
	case "DELETING":
		return u.fail(ctx, errE05(connID))
	default:
		return u.fail(ctx, errE07(OpUpdate, connID, Result{Conn: conn}))
	}

	removed := want.Removed(conn.Data)
	if strings.EqualFold(conn.Status, "ACTIVE") && conn.Name == want.Name && want.DataInSync(conn.Data) {
		return conn, nil, nil
	}

	// The wait can end at the deadline on an answer that needs a change: the
	// PATCH would run on a done context and send nothing.
	if ctx.Err() != nil {
		return u.fail(ctx, errE21(connID, u.start, Result{Conn: conn}))
	}

	data := want.Data
	reqID, err := c.PatchConnection(ctx, clusterID, connID, &model.ConnectionPatch{Name: want.Name, Data: &data})

	var warnings []string
	if len(removed) > 0 {
		warnings = append(warnings, warnW04(removed))
	}

	conn, mayHaveChanged, err := u.run(ctx, reqID, err)
	if err != nil {
		conn, _, err = u.fail(ctx, err)
		if !mayHaveChanged {
			warnings = nil
		}

		return conn, warnings, err
	}

	return conn, warnings, nil
}

type updater struct {
	c         *scylla.Client
	clusterID int64
	connID    int64
	start     time.Time
}

// fail returns err with a fresh read of the connection. A gone connection
// needs none, and the error that it no longer exists comes back with no
// connection.
func (u *updater) fail(ctx context.Context, err error) (*model.Connection, []string, error) {
	if err == errGone {
		return nil, nil, errE20(u.connID)
	}

	last, cancel := finalPass(ctx)
	defer cancel()

	conn, getErr := u.c.GetConnection(last, u.clusterID, u.connID)
	if getErr != nil {
		conn = nil
	}

	return conn, nil, err
}

// errGone tells fail that the connection is gone.
var errGone = errors.New("connection is gone")

// run turns the answer of the update call into a result: the connection
// once the update ended, else an error. mayHaveChanged tells that the error
// does not rule out that the update was applied in full or in part.
func (u *updater) run(
	ctx context.Context,
	reqID int64,
	patchErr error,
) (conn *model.Connection, mayHaveChanged bool, err error) {
	if patchErr != nil {
		code := scylla.APICode(patchErr)
		switch {
		case scylla.IsConnectionGone(patchErr):
			return nil, false, errGone
		// 085015 is a general error that can also follow an update the API
		// saved.
		case code == "" || code == "085015":
			return nil, true, errE24(u.connID, code)
		default:
			return nil, false, errE23(u.connID, code)
		}
	}

	r := Settle(ctx, u.c, u.clusterID, u.connID, reqID, OpUpdate)

	switch r.End {
	case EndActive:
		if r.Req.Completed() {
			return r.Conn, false, nil
		}

		return nil, false, errE25(u.connID, r.Req)
	case EndFailed:
		return nil, true, errE26(u.connID, r, reqID)
	case EndDeleting:
		return nil, false, errE05(u.connID)
	case EndGone:
		return nil, false, errGone
	case EndTimeout:
		return nil, true, errE21(u.connID, u.start, r)
	default:
		return nil, true, errE07(OpUpdate, u.connID, r)
	}
}
