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

// IsEncryptionAtRestUnavailableErr reports whether err is API error 040723:
// "Account does not have encryption at rest enabled". It means the account is
// not entitled to encryption at rest, not that the request was malformed.
func IsEncryptionAtRestUnavailableErr(err error) bool {
	if e := new(APIError); errors.As(err, &e) && e.Code == "040723" {
		return true
	}
	return false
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

func makeError(text string, errCodes map[string]string, r *http.Response) *APIError {
	var err APIError
	if _, e := strconv.Atoi(text); e == nil {
		err.Code = text

		switch text := errCodes[text]; {
		case err.Message == "" && text == "":
			err.Message = "Request has failed. For more details consult the error code"
		case err.Message == "":
			err.Message = text
		case text != "":
			err.Message = err.Message + " (" + text + ")"
		}
	} else {
		err.Message = text
	}
	if err.URL == "" {
		err.URL = r.Request.URL.String()
	}
	if err.StatusCode == 0 {
		err.StatusCode = r.StatusCode
	}
	err.Method = r.Request.Method
	return &err
}

func (err *APIError) Error() string {
	return fmt.Sprintf("Error %q: %s (http status %d, method %s url %q)", err.Code, err.Message, err.StatusCode, err.Method, err.URL)
}
