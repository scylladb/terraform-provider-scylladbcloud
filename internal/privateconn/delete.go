package privateconn

import (
	"context"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

// Delete deletes connection connID and waits until it is gone. It returns
// nil only then; after any error the connection may still exist, and the
// caller keeps its ID so that the next call continues here.
//
// It waits while the connection is PENDING and sends nothing if that wait
// ends at the deadline, because a delete during a create or an update can
// leave cloud resources behind. It sends no delete while the connection is
// already DELETING.
func Delete(ctx context.Context, c *scylla.Client, k Kind, clusterID, connID int64) error {
	start := time.Now()

	conn, err := Read(ctx, c, k, clusterID, connID)
	switch {
	case err != nil:
		return err
	case conn == nil:
		return nil
	}

	// Accepted limit: a PENDING connection that has no request never
	// leaves PENDING, so every call refuses the delete as still PENDING.
	// Support must fix it.
	if strings.EqualFold(conn.Status, "PENDING") {
		r := Settle(ctx, c, clusterID, connID, 0, OpDelete)
		switch r.End {
		case EndGone:
			return nil
		// Accepted limit: the error says PENDING also when another
		// writer started a delete during the wait, or when the last look
		// at the deadline sees ACTIVE or FAILED. Run the same command again.
		case EndTimeout:
			return errE30(connID)
		case EndActive, EndFailed:
			// An end at the deadline counts as a timeout: the delete
			// call would run on a context that is already done.
			if ctx.Err() != nil {
				return errE30(connID)
			}
		default:
			return errE07(OpDelete, connID, r)
		}

		conn = r.Conn
	}

	// Accepted limit: a DELETING connection that has no request never
	// ends, so every call times out while DELETING. Support must fix it.
	var reqID int64
	if !strings.EqualFold(conn.Status, "DELETING") {
		var gone bool

		reqID, gone, err = deleteOnce(ctx, c, clusterID, connID)
		switch {
		case err != nil:
			return err
		case gone:
			return nil
		}
	}

	r := Settle(ctx, c, clusterID, connID, reqID, OpDelete)

	switch r.End {
	case EndGone:
		return nil
	case EndRequestDead:
		return errE34(connID, r)
	case EndTimeout:
		return errE35(connID, start, r)
	default:
		return errE07(OpDelete, connID, r)
	}
}

// deleteOnce sends the delete call. It returns the request ID, or gone when
// the connection no longer exists. The ID is 0 when the call may have been
// accepted and the connection is DELETING: an unclear answer or 083003 can
// follow a stored delete, and then no request ID is known.
func deleteOnce(ctx context.Context, c *scylla.Client, clusterID, connID int64) (reqID int64, gone bool, err error) {
	reqID, err = c.DeleteConnection(ctx, clusterID, connID)
	if err == nil {
		return reqID, false, nil
	}

	if scylla.IsConnectionGone(err) {
		return 0, true, nil
	}

	const notDeleted = "083003"

	code := scylla.APICode(err)
	if code != "" && code != notDeleted {
		return 0, false, errE31(connID, code)
	}

	last, cancel := finalPass(ctx)
	defer cancel()

	conn, getErr := c.GetConnection(last, clusterID, connID)
	switch {
	case scylla.IsConnectionGone(getErr):
		return 0, true, nil
	case getErr == nil && strings.EqualFold(conn.Status, "DELETING"):
		return 0, false, nil
	case code == notDeleted:
		return 0, false, errE31(connID, code)
	case getErr != nil:
		return 0, false, errE33(connID, nil, getErr)
	default:
		return 0, false, errE33(connID, conn, nil)
	}
}
