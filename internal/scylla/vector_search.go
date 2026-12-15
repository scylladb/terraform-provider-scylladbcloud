package scylla

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// ListVectorSearchInstances lists the instance types that vector search
// nodes can use in a region.
func (c *Client) ListVectorSearchInstances(ctx context.Context, providerID, regionID int64) ([]model.CloudProviderInstance, error) {
	return c.listInstances(ctx, providerID, regionID, "target", "VECTOR_SEARCH")
}

func (c *Client) vectorSearchPath(clusterID, dcID int64) string {
	return fmt.Sprintf("/account/%d/cluster/%d/dc/%d/vector-search", c.AccountID, clusterID, dcID)
}

// GetVectorSearch returns the vector search nodes of a datacenter.
func (c *Client) GetVectorSearch(ctx context.Context, clusterID, dcID int64) (*model.VectorSearch, error) {
	var result model.VectorSearch
	if err := c.get(ctx, c.vectorSearchPath(clusterID, dcID), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// InstallVectorSearch queues the install of vector search nodes in a
// datacenter that has none.
func (c *Client) InstallVectorSearch(ctx context.Context, clusterID, dcID int64, req model.VectorSearchRequest) (*model.ClusterRequest, error) {
	return c.queueRequest(ctx, http.MethodPost, c.vectorSearchPath(clusterID, dcID), req)
}

// ResizeVectorSearch queues a change of the number and of the instance type
// of the vector search nodes of a datacenter.
func (c *Client) ResizeVectorSearch(ctx context.Context, clusterID, dcID int64, req model.VectorSearchRequest) (*model.ClusterRequest, error) {
	return c.queueRequest(ctx, http.MethodPatch, c.vectorSearchPath(clusterID, dcID), req)
}

// DeleteVectorSearch queues the delete of all vector search nodes of a
// datacenter.
func (c *Client) DeleteVectorSearch(ctx context.Context, clusterID, dcID int64) (*model.ClusterRequest, error) {
	return c.queueRequest(ctx, http.MethodDelete, c.vectorSearchPath(clusterID, dcID), nil)
}

// VectorSearchEnabled reports whether a datacenter has the vector search
// flag. Only the cluster details show it. It does not use GetCluster,
// because GetCluster accepts only a cluster with one datacenter. Without
// enriched=true, other fields of a datacenter do not match model.Datacenter,
// so it decodes only the fields that it uses.
func (c *Client) VectorSearchEnabled(ctx context.Context, clusterID, dcID int64) (bool, error) {
	type datacenter struct {
		ID           int64                        `json:"id"`
		VectorSearch model.DatacenterVectorSearch `json:"vectorSearch"`
	}
	var result struct {
		Cluster struct {
			Datacenters []datacenter `json:"dataCenters"`
		} `json:"cluster"`
	}
	if err := c.get(ctx, fmt.Sprintf("/account/%d/cluster/%d", c.AccountID, clusterID), &result); err != nil {
		return false, err
	}
	dcs := result.Cluster.Datacenters
	i := slices.IndexFunc(dcs, func(dc datacenter) bool { return dc.ID == dcID })
	return i >= 0 && dcs[i].VectorSearch.Enabled, nil
}

// vectorSearchChanges are the request types that add or remove vector
// search nodes. Only ScyllaDB Cloud support starts the requests of one node.
var vectorSearchChanges = []string{
	"INSTALL_VECTOR_SEARCH", "RESIZE_VECTOR_SEARCH", "DELETE_VECTOR_SEARCH",
	"ADD_VECTOR_SEARCH_NODE", "REPLACE_VECTOR_SEARCH_NODE", "DELETE_VECTOR_SEARCH_NODE", "START_VECTOR_SEARCH_NODE",
}

// VectorSearchChangeInProgress reports whether a request that adds or
// removes vector search nodes of a cluster is QUEUED or IN_PROGRESS.
func (c *Client) VectorSearchChangeInProgress(ctx context.Context, clusterID int64) (bool, error) {
	for _, status := range []string{"QUEUED", "IN_PROGRESS"} {
		reqs, err := c.ListClusterRequest(ctx, clusterID, ListClusterRequestParams{Status: status})
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(reqs, func(r model.ClusterRequest) bool { return slices.Contains(vectorSearchChanges, r.RequestType) }) {
			return true, nil
		}
	}
	return false, nil
}
