package privateconn

import (
	"context"
	"slices"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// Create makes a connection and waits until it is ACTIVE; req.Type must be
// k.ConnType. It returns the last connection it read, also with an error,
// and the warnings of a create that worked.
//
// saveID is called with the connection ID before the wait starts, so that an
// error or a timeout leaves the connection in state, and with 0 when the
// connection is deleted while it is created.
//
// When the create answer is lost, the connection may exist, so Create looks
// for exactly one new connection of this type and name, and adopts it.
func Create(
	ctx context.Context,
	c *scylla.Client,
	k Kind,
	clusterID int64,
	req *model.ConnectionCreate,
	saveID func(int64),
) (*model.Connection, []string, error) {
	start := time.Now()

	// A failed list only turns adoption off, so that a list error does not
	// stop the create.
	before, listErr := c.ListConnections(ctx, clusterID, k.ConnType)
	known := make(map[int64]bool, len(before))
	for _, conn := range before {
		known[conn.ID] = true
	}

	var warnings []string

	connID, reqID, err := c.CreateConnection(ctx, clusterID, req)
	if err != nil {
		code := scylla.APICode(err)

		// 080020 is a general error that the API also returns after it wrote
		// the connection.
		if code != "" && code != "080020" {
			return nil, nil, errE02(req.Name, code)
		}

		if listErr != nil {
			return nil, nil, errE03(req.Name, clusterID, unlistedWhy(clusterID))
		}

		look := &lookup{c: c, k: k, clusterID: clusterID, name: req.Name, known: known}
		if code == "080020" {
			look.once(ctx)
		} else {
			look.until(ctx, AdoptWait)
		}

		switch {
		case len(look.found) == 1:
			connID, reqID = look.found[0], 0
			warnings = append(warnings, warnW01(connID, req.Name, clusterID))
		case len(look.found) > 1:
			return nil, nil, errE03(req.Name, clusterID, manyWhy(look.found))
		case code == "080020" && look.err == nil:
			return nil, nil, errE02(req.Name, code)
		case look.err != nil:
			return nil, nil, errE03(req.Name, clusterID, unlistedWhy(clusterID))
		default:
			return nil, nil, errE03(req.Name, clusterID, noneWhy(clusterID))
		}
	}

	saveID(connID)

	r := Settle(ctx, c, clusterID, connID, reqID, OpCreate)

	switch r.End {
	case EndActive:
		if r.Req != nil && !r.Req.Completed() {
			return r.Conn, nil, errE09(connID, r.Req)
		}
		if pp := r.Conn.Data.ProxyProtocolV2; pp != nil && !*pp {
			warnings = append(warnings, warnW03(connID, clusterID))
		}

		return r.Conn, warnings, nil
	case EndGone:
		saveID(0)
		return r.Conn, nil, errE04(connID)
	case EndDeleting:
		return r.Conn, nil, errE05(connID)
	case EndFailed:
		return r.Conn, nil, errE06(connID, r)
	case EndTimeout:
		return r.Conn, nil, errE08(connID, start, r)
	default:
		return r.Conn, nil, errE07(OpCreate, connID, r)
	}
}

// lookup finds the connections that a create may have written.
//
// Accepted limit: a connection of the same type and name that another writer
// creates in the same window is adopted when it is the only candidate.
type lookup struct {
	c         *scylla.Client
	k         Kind
	clusterID int64
	name      string
	known     map[int64]bool

	found []int64 // candidates of the last look
	err   error   // error of the last look
}

func (l *lookup) once(ctx context.Context) {
	// The look must finish when the wait that led to it was cancelled.
	last, cancel := finalPass(ctx)
	defer cancel()

	l.found, l.err = nil, nil

	list, err := l.c.ListConnections(last, l.clusterID, l.k.ConnType)
	if err != nil {
		l.err = err
		return
	}

	for _, conn := range list {
		if !l.known[conn.ID] && conn.Name == l.name {
			l.found = append(l.found, conn.ID)
		}
	}
	slices.Sort(l.found)
}

// until looks every c.PollInterval until it finds a candidate, the time
// limit passes or ctx ends.
func (l *lookup) until(ctx context.Context, limit time.Duration) {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()

	t := time.NewTicker(l.c.PollInterval)
	defer t.Stop()

	for {
		l.once(ctx)
		if len(l.found) > 0 {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-t.C:
		}
	}
}
