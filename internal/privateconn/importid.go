package privateconn

import (
	"strconv"
	"strings"
)

// ParseImportID splits "<cluster_id>/<connection_id>".
func ParseImportID(id string) (clusterID, connID int64, err error) {
	cluster, conn, ok := strings.Cut(id, "/")
	if !ok {
		return 0, 0, errE40(id)
	}

	clusterID, cerr := strconv.ParseInt(cluster, 10, 64)
	connID, nerr := strconv.ParseInt(conn, 10, 64)
	if cerr != nil || nerr != nil || clusterID <= 0 || connID <= 0 {
		return 0, 0, errE40(id)
	}

	return clusterID, connID, nil
}
