package privateconn

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func errE01(name string, clusterID int64, names []string) error {
	return fmt.Errorf(
		"datacenter %q was not found in cluster %d; its ACTIVE datacenters are: %s. "+
			"Use scylladbcloud_cluster.<name>.datacenter or the name shown in the ScyllaDB Cloud console",
		name,
		clusterID,
		strings.Join(names, ", "),
	)
}

func errE01c(k Kind, name string, clusterID int64, dcCloud string) error {
	return fmt.Errorf(
		"%s needs a datacenter on %s, and datacenter %s of cluster %d runs on %s",
		k.ResourceType,
		k.Cloud,
		name,
		clusterID,
		dcCloud,
	)
}

func errE40(id string) error {
	return fmt.Errorf("import ID must be <cluster_id>/<connection_id>, for example 123/45; got %q", id)
}

func errDatacenterNotActive(clusterID, dcID int64) error {
	return fmt.Errorf("datacenter ID %d of cluster %d is not ACTIVE yet; retry the import when it is", dcID, clusterID)
}

const noReason = "the service gave no reason; see the connection in the ScyllaDB Cloud console"

// reason tells why the API says a connection failed.
func reason(conn *model.Connection) string {
	if conn == nil || conn.Error == nil {
		return noReason
	}

	return fmt.Sprintf("%s (%s)", conn.Error.Message, conn.Error.Code)
}

func errE02(name, code string) error {
	return fmt.Errorf("connection %q was not created: %s (API error %s)", name, Hint(code), code)
}

func errE03(name string, clusterID int64, why string) error {
	return fmt.Errorf(
		"the API did not confirm the create request for connection %q, and %s. "+
			"If one appears in the ScyllaDB Cloud console, "+
			"import it (terraform import with the ID %d/<connection id>) "+
			"or delete it before the next apply; otherwise the next apply creates another connection",
		name,
		why,
		clusterID,
	)
}

func noneWhy(clusterID int64) string {
	return "no new connection with that name is visible in cluster " + strconv.FormatInt(clusterID, 10)
}

func unlistedWhy(clusterID int64) string {
	return "the connections of cluster " + strconv.FormatInt(clusterID, 10) + " could not be listed"
}

func manyWhy(ids []int64) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatInt(id, 10)
	}

	return "several new connections with that name appeared: " + strings.Join(s, ", ")
}

func errE04(connID int64) error {
	return fmt.Errorf("connection %d was deleted outside Terraform while it was being created", connID)
}

func errE05(connID int64) error {
	return fmt.Errorf(
		"connection %d is being deleted by another operation; wait until it is gone, then apply again",
		connID,
	)
}

func errE06(connID int64, r Result) error {
	var ended string
	if r.Req != nil {
		ended = fmt.Sprintf(" (request %d ended %s)", r.Req.ID, r.Req.Status)
	}

	return fmt.Errorf(
		"connection %d was created but is FAILED: %s%s. "+
			"Terraform keeps it as tainted: the next apply deletes it "+
			"and creates a new connection with a new service_name",
		connID,
		reason(r.Conn),
		ended,
	)
}

func errE07(connID int64, r Result) error {
	var seen []string
	if r.Req != nil && r.Req.Status != "" {
		seen = append(seen, fmt.Sprintf("request %d is %s", r.Req.ID, r.Req.Status))
	}
	switch {
	case r.Conn == nil:
	case r.Conn.Status == "":
		seen = append(seen, "connection has no status")
	default:
		seen = append(seen, fmt.Sprintf("connection is %s", r.Conn.Status))
	}
	if r.Err != nil {
		seen = append(seen, fmt.Sprintf("last API error: %v", r.Err))
	}
	if len(seen) == 0 {
		seen = append(seen, "no answer was read")
	}

	contact := fmt.Sprintf("connection ID %d", connID)
	if r.Req != nil && r.Req.ID != 0 {
		contact += fmt.Sprintf(" and request ID %d", r.Req.ID)
	}

	return fmt.Errorf(
		"cannot tell the state of connection %d: %s. The operation may still be running. "+
			"Terraform keeps it as tainted: the next apply deletes it and creates a new connection; "+
			"to keep it once it is ACTIVE, run \"terraform untaint\" on this resource, "+
			"or contact ScyllaDB Cloud support with %s",
		connID,
		strings.Join(seen, ", "),
		contact,
	)
}

// seenText tells the connection status and the request of r for a timeout
// text. It leaves the request out when r has none.
func seenText(r Result) string {
	status := "unknown"
	if r.Conn != nil {
		status = r.Conn.Status
	}

	seen := "status " + status
	switch {
	case r.Req == nil:
	case r.Req.Status == "":
		seen += fmt.Sprintf("; request %d not read", r.Req.ID)
	default:
		seen += fmt.Sprintf("; request %d %s at %d%%", r.Req.ID, r.Req.Status, r.Req.ProgressPercent)
	}

	return seen
}

func errE08(connID int64, start time.Time, r Result) error {
	return fmt.Errorf(
		"timed out after %s waiting for connection %d (%s). The service keeps working on it. "+
			"Terraform keeps it as tainted: the next apply waits for the create to end, "+
			"deletes the connection and creates a new one with a new service_name. "+
			"To keep it once it is ACTIVE, run \"terraform untaint\" on this resource. "+
			"To allow more time, raise timeouts { create = ... }. "+
			"A request that stays QUEUED waits for another operation on the cluster",
		time.Since(start).Round(time.Second),
		connID,
		seenText(r),
	)
}

func errE09(connID int64, req *model.ClusterRequest) error {
	return fmt.Errorf(
		"connection %d is ACTIVE, but its create request %d ended %s, so the connection may not work. "+
			"Terraform keeps it as tainted: the next apply deletes it "+
			"and creates a new connection with a new service_name. "+
			"To keep it, run \"terraform untaint\" on this resource, "+
			"or contact ScyllaDB Cloud support with connection ID %d and request ID %d",
		connID,
		req.ID,
		req.Status,
		connID,
		req.ID,
	)
}

func errE10(connID, clusterID int64, err error) error {
	return fmt.Errorf("cannot read connection %d of cluster %d: %w", connID, clusterID, err)
}

func errE11(k Kind, connID int64, connType string) error {
	return fmt.Errorf(
		"connection %d has type %s; %s manages %s connections only",
		connID,
		connType,
		k.ResourceType,
		k.ConnType,
	)
}

func warnW01(connID int64, name string, clusterID int64) string {
	return fmt.Sprintf(
		"the API did not confirm the create request, but connection %d named %q appeared in cluster %d; "+
			"Terraform adopted it.",
		connID,
		name,
		clusterID,
	)
}

func warnW03(connID, clusterID int64) string {
	return fmt.Sprintf(
		"connection %d was created without Proxy Protocol v2, because cluster %d has no listener for it: "+
			"drivers cannot reach a node's shard directly through this connection. "+
			"Contact ScyllaDB Cloud support to add the listener.",
		connID,
		clusterID,
	)
}
