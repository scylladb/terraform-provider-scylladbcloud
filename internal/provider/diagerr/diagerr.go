// Package diagerr makes the error diagnostics that the provider shows to the
// user. Each error has the same format:
//
//   - The summary tells what failed and gives the resource ID.
//   - The detail gives the cause, such as the API error code and message.
//   - The detail then tells what the user can do.
package diagerr

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

const (
	// Retry is the action for an error that can go away.
	Retry = "Try again. If the error continues, contact ScyllaDB Cloud support."
	// Support is the action for an error that only ScyllaDB Cloud support can
	// correct, such as an API reply that the provider does not expect.
	Support = "Contact ScyllaDB Cloud support and give them this error."
	// timeout is the action for an operation that did not complete in time.
	timeout = `Increase the time limit in the "timeouts" block. Then try again.`
	// Configure is the action for an error that Config marks.
	Configure = "Correct the configuration. Then try again."
)

// configError is an error in the configuration of the user.
type configError struct{ error }

func (e configError) Unwrap() error { return e.error }

// Config marks err as an error in the configuration, such as a region that
// ScyllaDB Cloud does not have. The text of err does not change. It returns
// nil for a nil err.
func Config(err error) error {
	if err == nil {
		return nil
	}
	return configError{err}
}

// Errorf returns an error diagnostic for an operation that failed because of
// err. format and a make the summary. The action in the detail comes from err.
func Errorf(err error, format string, a ...any) diag.Diagnostics {
	return WithAction(err, action(err), format, a...)
}

// WithAction returns an error diagnostic with the action that the caller
// gives. err can be nil when the summary and the action tell all.
func WithAction(err error, action, format string, a ...any) diag.Diagnostics {
	detail := action
	if err != nil {
		detail = err.Error() + "\n\n" + action
	}
	return diag.Diagnostics{{
		Severity: diag.Error,
		Summary:  fmt.Sprintf(format, a...),
		Detail:   detail,
	}}
}

// Internal returns an error diagnostic for an error that the user cannot
// correct, such as a failed write to the state. It returns nil for a nil err.
func Internal(err error) diag.Diagnostics {
	if err == nil {
		return nil
	}
	return WithAction(err, Support, "The provider has an internal error")
}

// ParseID returns the numeric ID of the resource ID id. resource names the
// resource in the error, such as "allowlist rule". Only an import can set an
// ID that is not a number.
func ParseID(id, resource string) (int64, diag.Diagnostics) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, WithAction(nil, fmt.Sprintf("Import the %s with its numeric ID.", resource),
			"The %s ID %q is not a number", resource, id)
	}
	return n, nil
}

// action returns what the user can do about err.
func action(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return timeout
	}
	if errors.As(err, new(configError)) {
		return Configure
	}
	var apiErr *scylla.APIError
	if !errors.As(err, &apiErr) {
		return Retry
	}
	if apiErr.Code != "" {
		return correctAPIError + fmt.Sprintf(" If the error continues, contact ScyllaDB Cloud support and give them error code %s.", apiErr.Code)
	}
	// Without a code, only a 4xx status tells of a request that the user can
	// correct. A gateway error or a reply that is not JSON can go away.
	if apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 {
		return Retry
	}
	return correctAPIError + " If the error continues, contact ScyllaDB Cloud support."
}

const correctAPIError = "Correct the problem that the API error shows. Then try again."
