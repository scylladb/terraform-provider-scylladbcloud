package scylla

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func IsClusterDeletedErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Message == "CLUSTER_DELETED" {
		return true
	}
	return false
}

func IsClusterConnectionDeletedErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Code == "083002" {
		return true
	}
	return false
}

// renameRefusedCodes are the errors of a cluster rename that the API sends
// before it queues the rename request: invalid request format, cluster not
// ACTIVE, invalid name format and name already used. The API answers them
// with HTTP 200, so MayHaveRun cannot tell them from other errors. The list
// does not have 044002 (general error), because the API also sends it when
// it fails after it queued the request.
var renameRefusedCodes = []string{"044001", "044003", "044004", "044005"}

// IsRenameRefusedErr reports whether the API refused a cluster rename and
// queued no request.
func IsRenameRefusedErr(err error) bool {
	e := new(APIError)
	return errors.As(err, &e) && slices.Contains(renameRefusedCodes, e.Code)
}

// IsEncryptionModeRefusedErr reports whether err is API error 041500:
// "Unable to change encryption mode". The API sends it before it queues the
// request, for example when the cluster is not ACTIVE or already has the
// mode.
func IsEncryptionModeRefusedErr(err error) bool {
	e := new(APIError)
	return errors.As(err, &e) && e.Code == "041500"
}

func IsDeletedErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Code == "040001" {
		return true
	}
	return false
}

// ClusterDeleteState tells how far the delete of a cluster is.
type ClusterDeleteState int

const (
	// ClusterNotDeleted is also the state for an error that does not show a
	// delete, such as a 5xx or an expired token.
	ClusterNotDeleted ClusterDeleteState = iota
	// ClusterDeleting is the state for CLUSTER_DELETED. The API sends it while
	// the cluster is PENDING_DELETE.
	ClusterDeleting
	// ClusterDeleted is the state for error 040001 or status DELETED.
	ClusterDeleted
)

// ClusterDeleteStateOf returns the delete state that the result of a call
// for a cluster shows. cl is nil for a call that does not read the cluster.
func ClusterDeleteStateOf(cl *model.Cluster, err error) ClusterDeleteState {
	switch {
	case IsDeletedErr(err), err == nil && cl != nil && strings.EqualFold(cl.Status, "DELETED"):
		return ClusterDeleted
	case IsClusterDeletedErr(err):
		return ClusterDeleting
	}
	return ClusterNotDeleted
}

// IsVPCPeeringNotFoundErr reports whether err is API error 041141: "VPC
// peering connection not found". The API returns it with HTTP status 200 for
// a VPC peering that was deleted.
func IsVPCPeeringNotFoundErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Code == "041141" {
		return true
	}
	return false
}

// IsForbiddenErr reports whether err is API error 000002: "Forbidden". The
// API sends it for a resource of another account, and also for an allowlist
// rule that is not active. Thus it alone does not show that a resource is
// gone.
func IsForbiddenErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Code == "000002" {
		return true
	}
	return false
}

// IsEncryptionDisabledErr reports whether err is API error 041201:
// "Encryption must be enabled to retrieve cluster public certificate".
func IsEncryptionDisabledErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Code == "041201" {
		return true
	}
	return false
}

// IsDatacenterNotFoundErr reports whether err is API error 0420004:
// "Datacenter not found". The API sends it for a datacenter ID that it does
// not have.
func IsDatacenterNotFoundErr(err error) bool {
	return hasCode(err, "0420004")
}

// IsVectorSearchInstalledErr reports whether err is API error 046102: "Vector
// search is already installed". The API sends it for an install in a
// datacenter that has active vector search nodes.
func IsVectorSearchInstalledErr(err error) bool {
	return hasCode(err, "046102")
}

// IsVectorSearchEnabledErr reports whether err is API error 046115: "Vector
// search is already enabled in this datacenter". The API sends it for an
// install in a datacenter that has vector search turned on, also when it has
// no nodes.
func IsVectorSearchEnabledErr(err error) bool {
	return hasCode(err, "046115")
}

// IsUnknownErr reports whether err is the API error UNKNOWN_ERROR. The API
// sends it, with no code, for an error that it does not name.
func IsUnknownErr(err error) bool {
	e := new(APIError)
	return errors.As(err, &e) && e.Message == "UNKNOWN_ERROR"
}

func hasCode(err error, code string) bool {
	e := new(APIError)
	return errors.As(err, &e) && e.Code == code
}

func IsNotFound(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.StatusCode == http.StatusNotFound {
		return true
	}
	return false
}

// APIError represents an error that occurred while calling the API.
type APIError struct {
	URL        string
	Code       string
	Message    string
	Method     string
	StatusCode int
}

// makeError makes the error for the error field of an API reply. The field
// holds an error code, or a text when the API has no code for the error.
func makeError(text string, errCodes map[string]string, r *http.Response) *APIError {
	err := &APIError{
		URL:        r.Request.URL.String(),
		Message:    text,
		Method:     r.Request.Method,
		StatusCode: r.StatusCode,
	}
	if _, e := strconv.Atoi(text); e == nil {
		err.Code = text
		err.Message = errCodes[text]
		if err.Message == "" {
			err.Message = "The provider has no message for this error code"
		}
	}
	return err
}

// Error returns the error code and the message. The trace log has the
// request method, the path and the HTTP status.
func (err *APIError) Error() string {
	if err.Code == "" {
		return "API error: " + err.Message
	}
	return fmt.Sprintf("API error %s: %s", err.Code, err.Message)
}
