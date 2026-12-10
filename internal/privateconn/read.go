package privateconn

import (
	"context"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

const readTries = 3

// Read returns connection connID, or nil when the API says it is gone; a
// connection of another type than k.ConnType is an error. Backend errors come
// and go, so after any other error it reads again, c.PollInterval later, up
// to readTries reads in all, except after an error that says the token cannot
// use the cluster.
func Read(ctx context.Context, c *scylla.Client, k Kind, clusterID, connID int64) (*model.Connection, error) {
	var err error

	for i := range readTries {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, errE10(connID, clusterID, err)
			case <-time.After(c.PollInterval):
			}
		}

		var conn *model.Connection
		conn, err = c.GetConnection(ctx, clusterID, connID)
		switch {
		case err == nil:
			if conn.Type != k.ConnType {
				return nil, errE11(k, connID, conn.Type)
			}

			return conn, nil
		case scylla.IsConnectionGone(err):
			return nil, nil
		case scylla.APICode(err) == "000002":
			return nil, errE10(connID, clusterID, err)
		}
	}

	return nil, errE10(connID, clusterID, err)
}
