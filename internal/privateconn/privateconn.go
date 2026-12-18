// Package privateconn holds the lifecycle that the private connection
// resources share: create, read, update and delete of a connection through
// the API, the wait for the cluster request that does the work, and the
// error texts of each outcome.
//
// A connection is created and changed by a cluster request, and the API
// answers a write before the request ends. The functions here wait for the
// request and for the connection status, and never write while the
// connection is PENDING or DELETING.
package privateconn

import (
	"time"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// Kind describes the connection type that a resource manages.
type Kind struct {
	// ResourceType is the Terraform resource type that the error texts name,
	// such as "scylladbcloud_aws_private_link".
	ResourceType string
	// ConnType is the API type of the connections that the resource manages,
	// such as "AWS_PRIVATE_LINK".
	ConnType string
	// Cloud is the cloud that the datacenter of a connection must run on,
	// such as "AWS", compared with Datacenter.CloudProvider.Name ignoring case.
	Cloud string
}

// Op is the operation a wait belongs to.
type Op int

const (
	OpCreate Op = iota
	OpUpdate
	OpDelete
)

// End tells why a wait ended.
type End int

const (
	// EndActive means the connection is ACTIVE and no request is open.
	EndActive End = iota + 1
	// EndFailed means the connection is FAILED and no request is open.
	EndFailed
	// EndGone means the API says that the connection or its cluster is gone.
	EndGone
	// EndDeleting means the connection is DELETING in a create or an update
	// wait.
	EndDeleting
	// EndRequestDead means the request ended without completing while the
	// connection is still PENDING, or DELETING in a delete wait.
	EndRequestDead
	// EndUnknownStatus means the connection has a status that the wait does
	// not know.
	EndUnknownStatus
	// EndLost means polls failed for LostAfter, or the API denied access.
	EndLost
	// EndTimeout means ctx ended and the last pass found none of the ends
	// above.
	EndTimeout
)

// Result is the outcome of a wait.
type Result struct {
	Conn *model.Connection     // last good answer, also on Timeout and Lost
	Req  *model.ClusterRequest // nil when reqID is 0; ID only if never read
	End  End
	Err  error // last poll error
}

// Desired is the state that an update applies. Update calls both functions,
// so both must be set.
type Desired struct {
	Name string
	// Data is what Update sends; TLS stays nil (tls is ForceNew).
	Data       model.ConnectionSettings
	DataInSync func(model.ConnectionData) bool // set compare of the access list
	// Removed returns the access list entries that the connection has and
	// Data lacks.
	Removed func(model.ConnectionData) []string
}

// The waits and limits below are variables so that tests can shorten them.
var (
	// LostAfter is how long polls may fail before a wait gives up.
	LostAfter = 5 * time.Minute
	// FinalPass bounds a read that must run even when the caller's context
	// may have ended, such as the last pass of a wait.
	FinalPass = 30 * time.Second
	// AdoptWait is how long Create looks for a connection after an unclear
	// create answer, because the connection can appear after such an answer.
	AdoptWait = 2 * time.Minute
)
