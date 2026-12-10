package scylla

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

const connectionsPath = "/account/%d/cluster/%d/network/vpc/connection"

// GetConnection reads a connection of any type; the caller checks Type.
// If the connection or its cluster is deleted, the error satisfies
// IsConnectionGone.
func (c *Client) GetConnection(ctx context.Context, clusterID, connectionID int64) (*model.Connection, error) {
	var result model.Connection

	path := fmt.Sprintf(connectionsPath+"/%d", c.AccountID, clusterID, connectionID)
	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// ListConnections returns the connections of type connType, in the order of
// the API. The API returns all types, so this function filters them. A
// connection belongs to a network region, not to a cluster, so the list also
// has connections that other clusters in the same network created.
func (c *Client) ListConnections(ctx context.Context, clusterID int64, connType string) ([]model.Connection, error) {
	var result struct {
		Connections []model.Connection `json:"connections"`
	}

	path := fmt.Sprintf(connectionsPath, c.AccountID, clusterID)
	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	var out []model.Connection
	for _, conn := range result.Connections {
		if conn.Type == connType {
			out = append(out, conn)
		}
	}

	return out, nil
}

// CreateConnection starts creating a connection. It returns the connection
// ID and the ID of the cluster request that sets it up. If the error has no
// API code, or has the general error code 080020, the connection may exist
// (see HasAPICode).
func (c *Client) CreateConnection(
	ctx context.Context,
	clusterID int64,
	req *model.ConnectionCreate,
) (connectionID, requestID int64, err error) {
	var result struct {
		ID           int64 `json:"id"`
		ConnectionID int64 `json:"connectionId"`
	}

	path := fmt.Sprintf(connectionsPath, c.AccountID, clusterID)
	if err := c.post(ctx, path, req, &result); err != nil {
		return 0, 0, err
	}

	// The API answered without the IDs. The error has no API code, so the
	// caller handles it as a create that may have run.
	if result.ConnectionID == 0 || result.ID == 0 {
		return 0, 0, fmt.Errorf(
			"the create answer has no connection or request ID (connection %d, request %d)",
			result.ConnectionID,
			result.ID,
		)
	}

	return result.ConnectionID, result.ID, nil
}

// PatchConnection starts an update of a private connection and returns the
// cluster request ID. req must not be nil. For other connection types the
// API returns the connection itself, so the returned ID is the connection ID.
func (c *Client) PatchConnection(
	ctx context.Context,
	clusterID int64,
	connectionID int64,
	req *model.ConnectionPatch,
) (requestID int64, err error) {
	return c.connectionRequest(ctx, http.MethodPatch, clusterID, connectionID, req)
}

// RecreateConnection starts a PUT of a transit gateway or VPC peering
// connection and returns the cluster request ID. The API removes the cloud
// objects of the connection and makes them again from req. The connection
// keeps its ID and gets a new external ID. Only a PUT changes the data of
// these types.
func (c *Client) RecreateConnection(
	ctx context.Context,
	clusterID int64,
	connectionID int64,
	req *model.ClusterConnectionRecreateRequest,
) (requestID int64, err error) {
	return c.connectionRequest(ctx, http.MethodPut, clusterID, connectionID, req)
}

// DeleteConnection starts deleting a connection and returns the cluster
// request ID. The connection is gone when GetConnection returns an error that
// satisfies IsConnectionGone.
func (c *Client) DeleteConnection(ctx context.Context, clusterID, connectionID int64) (requestID int64, err error) {
	return c.connectionRequest(ctx, http.MethodDelete, clusterID, connectionID, nil)
}

// connectionRequest and CreateConnection (through post) use RetryOnce. It
// sends a write again only when the API cannot have run it: when the client
// could not connect, or after a 429, 423 or 425 answer. Sending a write twice
// is harmful: a second create makes a second connection, a second update
// conflicts with the first, a second PUT makes the cloud objects again, and a
// second delete starts another delete.
func (c *Client) connectionRequest(
	ctx context.Context,
	method string,
	clusterID int64,
	connectionID int64,
	reqBody any,
) (int64, error) {
	var result model.ClusterRequest

	path := fmt.Sprintf(connectionsPath+"/%d", c.AccountID, clusterID, connectionID)
	if err := c.retryCall(ctx, c.RetryOnce, method, path, reqBody, &result); err != nil {
		return 0, err
	}

	// As in CreateConnection, the error has no API code, so the caller
	// handles it as a write that may have run.
	if result.ID == 0 {
		return 0, fmt.Errorf("the %s answer has no request ID", method)
	}

	return result.ID, nil
}

// APICode returns the API error code in err's chain, or "" if there is none.
// Some API errors have no code, for example UNKNOWN_ERROR or a timeout.
func APICode(err error) string {
	if e := new(APIError); errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// HasAPICode reports whether err has an API error code. If a write fails
// without a code, for example after a timeout or a lost answer, it may have
// run. A code does not prove that the write did not run: the general error
// codes 080020 (create), 085015 (update) and 083003 (delete) also come back
// when the API fails after it saved the write. The caller decides for each
// code.
func HasAPICode(err error) bool {
	return APICode(err) != ""
}

// IsConnectionGone reports whether the API answered that the connection or
// its cluster is deleted. Other errors, including an HTTP 404 from a
// gateway, do not prove that the connection is gone.
func IsConnectionGone(err error) bool {
	return IsClusterConnectionDeletedErr(err) || IsDeletedErr(err)
}
