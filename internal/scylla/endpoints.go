package scylla

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// GetDefaultAccount returns the account of the API token.
func (c *Client) GetDefaultAccount(ctx context.Context) (*model.Account, error) {
	var result model.Account
	if err := c.get(ctx, "/account/default", &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) ListCloudProviders(ctx context.Context) ([]model.CloudProvider, error) {
	var result model.CloudProviders
	if err := c.get(ctx, "/deployment/cloud-providers", &result); err != nil {
		return nil, err
	}
	return result.CloudProviders, nil
}

func (c *Client) ListCloudProviderRegions(ctx context.Context, providerID int64) (*model.CloudProviderRegions, error) {
	var result model.CloudProviderRegions
	path := fmt.Sprintf("/deployment/cloud-provider/%d/regions", providerID)
	if err := c.get(ctx, path, &result, "defaults", "true"); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) ListScyllaVersions(ctx context.Context) (*model.ScyllaVersions, error) {
	var result model.ScyllaVersions

	path := "/deployment/scylla-versions"

	if err := c.get(ctx, path, &result, "defaults", "true"); err != nil {
		return nil, err
	}

	return &result, nil
}

func (c *Client) ListCloudProviderInstancesPerRegion(ctx context.Context, providerID int64, regionID int64) ([]model.CloudProviderInstance, error) {
	return c.listInstances(ctx, providerID, regionID)
}

func (c *Client) listInstances(ctx context.Context, providerID, regionID int64, query ...string) ([]model.CloudProviderInstance, error) {
	var result model.CloudProviderInstances
	path := fmt.Sprintf("/deployment/cloud-provider/%d/region/%d", providerID, regionID)
	if err := c.get(ctx, path, &result, query...); err != nil {
		return nil, err
	}
	return result.Instances, nil
}

// ListNewClusterInstances lists the instance types that the ScyllaDB Cloud
// console offers for a new cluster in a region.
func (c *Client) ListNewClusterInstances(ctx context.Context, providerID, regionID int64) ([]model.CloudProviderInstance, error) {
	return c.listInstances(ctx, providerID, regionID, "target", "NEW_CLUSTER")
}

// GetClusterBroadcastType returns the broadcast type of a cluster, PRIVATE or
// PUBLIC. ListClusters does not return it. Unlike GetCluster, it also works
// for a cluster that does not have exactly one datacenter. It decodes only
// this field: without enriched=true, other fields such as scyllaVersion do
// not match model.Cluster.
func (c *Client) GetClusterBroadcastType(ctx context.Context, clusterID int64) (string, error) {
	var result struct {
		Cluster struct {
			BroadcastType string `json:"broadcastType"`
		} `json:"cluster"`
	}

	path := fmt.Sprintf("/account/%d/cluster/%d", c.AccountID, clusterID)
	if err := c.get(ctx, path, &result); err != nil {
		return "", err
	}
	return result.Cluster.BroadcastType, nil
}

// GetClusterDetails returns the cluster with all its datacenters and nodes,
// from one request. The datacenters have no Scaling and no Topology.
func (c *Client) GetClusterDetails(ctx context.Context, clusterID int64) (*model.Cluster, error) {
	var result model.ClusterDetails

	path := fmt.Sprintf("/account/%d/cluster/%d", c.AccountID, clusterID)
	if err := c.get(ctx, path, &result, "enriched", "true"); err != nil {
		return nil, err
	}
	return &result.Cluster, nil
}

func (c *Client) GetCluster(ctx context.Context, clusterID int64) (*model.Cluster, error) {
	cluster, err := c.GetClusterDetails(ctx, clusterID)
	if err != nil {
		return nil, err
	}

	// Fetch datacenter topology if we have exactly one datacenter.
	// The GetCluster API doesn't return the Topology field which contains
	// availability zone IDs - we need to fetch it separately via GetDataCenter.
	if len(cluster.Datacenters) != 1 {
		return nil, fmt.Errorf("only single datacenter clusters are supported; got %d datacenters", len(cluster.Datacenters))
	}

	datacenter, err := c.GetDataCenter(ctx, clusterID, cluster.Datacenter.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to read datacenter %d: %w", cluster.Datacenter.ID, err)
	}
	cluster.Datacenter.Scaling = datacenter.Scaling
	cluster.Datacenter.Topology = datacenter.Topology
	cluster.Datacenters[0].Scaling = datacenter.Scaling
	cluster.Datacenters[0].Topology = datacenter.Topology

	return cluster, nil
}

// GetAccountCertificate returns the CA certificate of the account. An
// account has one only if ScyllaDB Cloud made it. Without it, the API sends
// UNKNOWN_ERROR.
func (c *Client) GetAccountCertificate(ctx context.Context) (*model.CACertificate, error) {
	var result model.CACertificate
	path := fmt.Sprintf("/account/%d/certificate", c.AccountID)
	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) GetClusterCertificate(ctx context.Context, clusterID int64) (*model.CACertificate, error) {
	var result model.CACertificate

	path := fmt.Sprintf("/account/%d/cluster/%d/certificate", c.AccountID, clusterID)
	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

func (c *Client) Bundle(ctx context.Context, clusterID int64) ([]byte, error) {
	var raw []byte

	path := fmt.Sprintf("/account/%d/cluster/%d/bundle", c.AccountID, clusterID)

	if err := c.get(ctx, path, &raw); err != nil {
		return nil, err
	}

	return raw, nil
}

func (c *Client) Connect(ctx context.Context, clusterID int64) (*model.ClusterConnectionInformation, error) {
	var result model.ClusterConnectionInformation

	path := fmt.Sprintf("/account/%d/cluster/connect", c.AccountID)

	if err := c.get(ctx, path, &result, "clusterId", strconv.FormatInt(clusterID, 10)); err != nil {
		return nil, err
	}

	dropEmptyAddresses(&result)

	return &result, nil
}

func (c *Client) CreateCluster(ctx context.Context, req *model.ClusterCreateRequest) (*model.ClusterRequest, error) {
	var result struct {
		RequestID int64 `json:"requestId"`
	}

	path := fmt.Sprintf("/account/%d/cluster", c.AccountID)

	if err := c.post(ctx, path, req, &result); err != nil {
		return nil, err
	}

	var clusterReq model.ClusterRequest

	path = fmt.Sprintf("/account/%d/cluster/request/%d", c.AccountID, result.RequestID)

	if err := c.get(ctx, path, &clusterReq); err != nil {
		return nil, &acceptedError{fmt.Errorf("the API accepted create request %d, but reading it failed: %w", result.RequestID, err)}
	}

	return &clusterReq, nil
}

func (c *Client) DeleteCluster(ctx context.Context, clusterID int64, clusterName string, backupRetentionDays int) (*model.ClusterRequest, error) {
	path := fmt.Sprintf("/account/%d/cluster/%d/delete", c.AccountID, clusterID)
	data := map[string]interface{}{
		"clusterName":         clusterName,
		"backupRetentionDays": backupRetentionDays,
	}
	return c.queueRequest(ctx, http.MethodPost, path, data)
}

func (c *Client) ResizeCluster(ctx context.Context, clusterID int64, dcID int64, instanceTypeID int64, wantedNodes int) (*model.ClusterRequest, error) {
	path := fmt.Sprintf("/account/%d/cluster/%d/resize", c.AccountID, clusterID)
	data := map[string]interface{}{
		"dcNodes": []map[string]interface{}{
			{
				"dcId":           dcID,
				"wantedSize":     wantedNodes,
				"instanceTypeId": instanceTypeID,
			},
		},
	}
	return c.queueRequest(ctx, http.MethodPost, path, data)
}

// RenameCluster sends a request to rename the cluster. The cluster must be
// ACTIVE.
func (c *Client) RenameCluster(ctx context.Context, clusterID int64, name string) (*model.ClusterRequest, error) {
	path := fmt.Sprintf("/account/%d/cluster/%d/name", c.AccountID, clusterID)
	return c.queueRequest(ctx, http.MethodPatch, path, map[string]string{"name": name})
}

// SetClientEncryptionMode sends a request to set the client-to-node
// encryption mode of the cluster to "encrypted" or "both". The API refuses
// the current mode.
func (c *Client) SetClientEncryptionMode(ctx context.Context, clusterID int64, mode string) (*model.ClusterRequest, error) {
	path := fmt.Sprintf("/account/%d/cluster/%d/encryption/mode", c.AccountID, clusterID)
	return c.queueRequest(ctx, http.MethodPut, path, map[string]string{"mode": mode})
}

func (c *Client) UpdateDcScalingPolicy(ctx context.Context, clusterID, dcID int64, scaling *model.Scaling) (*model.ClusterRequest, error) {
	var result model.ClusterRequest

	path := fmt.Sprintf("/account/%d/cluster/%d/dc/%d/scaling", c.AccountID, clusterID, dcID)
	if err := c.put(ctx, path, scaling, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// ListClusters lists the clusters of the account, and counts the clusters the
// API could not read. The list has no ID for those: a caller that does not
// find a resource in clusters cannot tell whether one of them has it.
func (c *Client) ListClusters(ctx context.Context) (clusters []model.ClusterSummary, unreadable int, err error) {
	var result struct {
		Clusters []struct {
			model.ClusterSummary

			// Error replaces the cluster fields for a cluster the API could
			// not read.
			Error json.RawMessage `json:"error"`
		} `json:"clusters"`
	}

	path := fmt.Sprintf("/account/%d/clusters", c.AccountID)

	if err := c.get(ctx, path, &result); err != nil {
		return nil, 0, err
	}

	clusters = make([]model.ClusterSummary, 0, len(result.Clusters))
	for _, entry := range result.Clusters {
		if len(entry.Error) > 0 {
			unreadable++
			continue
		}
		clusters = append(clusters, entry.ClusterSummary)
	}

	return clusters, unreadable, nil
}

type ListClusterRequestParams struct {
	// Type filters requests by type.
	// Example: ADD_DC, CREATE_CLUSTER, DELETE_CLUSTER.
	Type string

	// Status filters requests by status.
	// Allowed values: QUEUED, IN_PROGRESS, FAILED, COMPLETED.
	Status string
}

func (c *Client) ListClusterRequest(ctx context.Context, clusterID int64, params ListClusterRequestParams) ([]model.ClusterRequest, error) {
	var (
		result []model.ClusterRequest
		query  []string
	)

	if params.Type != "" {
		query = append(query, "type", params.Type)
	}

	if params.Status != "" {
		query = append(query, "status", params.Status)
	}

	path := fmt.Sprintf("/account/%d/cluster/%d/request", c.AccountID, clusterID)

	if err := c.get(ctx, path, &result, query...); err != nil {
		return nil, err
	}

	return result, nil
}

func (c *Client) GetClusterRequest(ctx context.Context, requestID int64) (model.ClusterRequest, error) {
	var result model.ClusterRequest
	path := fmt.Sprintf("/account/%d/cluster/request/%d", c.AccountID, requestID)
	err := c.get(ctx, path, &result)
	return result, err
}

func (c *Client) ListCloudAccounts(ctx context.Context) ([]model.CloudAccount, error) {
	var result []model.CloudAccount

	path := fmt.Sprintf("/account/%d/cloud-account", c.AccountID)
	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// ListAvailabilityZoneIDs lists the availability zones of a region in a cloud
// account, in sorted order. An instanceTypeID other than 0 keeps only the zones
// that offer the instance type. The API ignores an ID that does not exist and
// returns all zones.
func (c *Client) ListAvailabilityZoneIDs(ctx context.Context, cloudAccountID, regionID, instanceTypeID int64) ([]string, error) {
	var (
		result []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		query []string
	)

	if instanceTypeID != 0 {
		query = append(query, "instanceTypeId", strconv.FormatInt(instanceTypeID, 10))
	}

	path := fmt.Sprintf("/account/%d/cloud-account/%d/region/%d/zones", c.AccountID, cloudAccountID, regionID)
	if err := c.get(ctx, path, &result, query...); err != nil {
		return nil, err
	}

	azIDs := make([]string, 0, len(result))
	for _, item := range result {
		azIDs = append(azIDs, item.ID)
	}
	slices.Sort(azIDs)

	return azIDs, nil
}

func (c *Client) ListAllowlistRules(ctx context.Context, clusterID int64) ([]model.AllowedIP, error) {
	var result []model.AllowedIP

	path := fmt.Sprintf("/account/%d/cluster/%d/network/firewall/allowed", c.AccountID, clusterID)

	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) CreateAllowlistRule(ctx context.Context, clusterID int64, address string) ([]model.AllowedIP, error) {
	path := fmt.Sprintf("/account/%d/cluster/%d/network/firewall/allowed", c.AccountID, clusterID)

	var result []model.AllowedIP

	data := map[string]interface{}{
		"ipAddress": address,
	}

	if err := c.post(ctx, path, data, &result); err != nil {
		return nil, err
	}

	return result, nil
}

func (c *Client) DeleteAllowlistRule(ctx context.Context, clusterID, ruleID int64) error {
	path := fmt.Sprintf("/account/%d/cluster/%d/network/firewall/allowed/%d", c.AccountID, clusterID, ruleID)

	return c.delete(ctx, path, nil)
}

func (c *Client) ListDataCenters(ctx context.Context, clusterID int64) ([]model.Datacenter, error) {
	var result model.Datacenters

	path := fmt.Sprintf("/account/%d/cluster/%d/dcs", c.AccountID, clusterID)

	if err := c.get(ctx, path, &result, "enriched", "true"); err != nil {
		return nil, err
	}

	return result.Datacenters, nil
}

func (c *Client) GetDataCenter(ctx context.Context, clusterID, dcID int64) (result model.Datacenter, _ error) {
	path := fmt.Sprintf("/account/%d/cluster/%d/dc/%d", c.AccountID, clusterID, dcID)
	err := c.get(ctx, path, &result)
	return result, err
}

func (c *Client) ListClusterVPCPeerings(ctx context.Context, clusterID int64) ([]model.VPCPeering, error) {
	var result []model.VPCPeering

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/peer", c.AccountID, clusterID)

	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	return result, nil
}

func (c *Client) CreateClusterVPCPeering(ctx context.Context, clusterID int64, req *model.VPCPeeringRequest) (*model.VPCPeering, error) {
	var result struct {
		ID         int64  `json:"id"`
		ExternalID string `json:"externalId"`
	}

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/peer", c.AccountID, clusterID)

	if err := c.post(ctx, path, req, &result); err != nil {
		return nil, err
	}

	return c.GetClusterVPCPeering(ctx, clusterID, result.ID)
}

func (c *Client) GetClusterVPCPeering(ctx context.Context, clusterID, peerID int64) (*model.VPCPeering, error) {
	var result model.VPCPeering

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/peer/%d", c.AccountID, clusterID, peerID)

	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// UpdateClusterVPCPeeringCIDRs sets the CIDR blocks of the peer VPC. The API
// changes the routes and the firewall rules before it answers. It updates
// only a peering in status ACTIVE or INACTIVE. A second PUT with the same
// list changes nothing, so the client can send it again.
func (c *Client) UpdateClusterVPCPeeringCIDRs(ctx context.Context, clusterID, peerID int64, cidrs []string) error {
	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/peer/%d", c.AccountID, clusterID, peerID)
	req := struct {
		CIDRBlock string `json:"cidrBlock"`
	}{CIDRBlock: strings.Join(cidrs, ",")}

	return c.put(ctx, path, req, nil)
}

// DeleteClusterVPCPeering queues the delete of the VPC peering and returns
// the cluster request that deletes it.
func (c *Client) DeleteClusterVPCPeering(ctx context.Context, clusterID, peerID int64) (*model.ClusterRequest, error) {
	var result model.ClusterRequest

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/peer/%d", c.AccountID, clusterID, peerID)

	if err := c.delete(ctx, path, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// CreateClusterConnection returns the ID of the new connection. It does not
// read the connection, so that a failed read cannot hide an ID that the
// caller must keep.
func (c *Client) CreateClusterConnection(ctx context.Context, clusterID int64, req *model.ClusterConnectionCreateRequest) (int64, error) {
	var result struct {
		ID           int64 `json:"id"`
		ConnectionID int64 `json:"connectionID"`
	}

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/connection", c.AccountID, clusterID)

	if err := c.post(ctx, path, req, &result); err != nil {
		return 0, err
	}
	return result.ConnectionID, nil
}

func (c *Client) GetClusterConnection(ctx context.Context, clusterID, connectionID int64) (*model.ClusterConnection, error) {
	var result model.ClusterConnection

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/connection/%d", c.AccountID, clusterID, connectionID)

	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) ListClusterConnections(ctx context.Context, clusterID int64) ([]model.ClusterConnection, error) {
	result := struct {
		Connections []model.ClusterConnection
	}{}

	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/connection", c.AccountID, clusterID)

	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}

	return result.Connections, nil
}

func (c *Client) UpdateClusterConnections(ctx context.Context, clusterID, connectionID int64, req *model.ClusterConnectionUpdateRequest) error {
	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/connection/%d", c.AccountID, clusterID, connectionID)
	if err := c.patch(ctx, path, req, nil); err != nil {
		return err
	}

	return nil
}

func (c *Client) DeleteClusterConnection(ctx context.Context, clusterID, connectionID int64) error {
	path := fmt.Sprintf("/account/%d/cluster/%d/network/vpc/connection/%d", c.AccountID, clusterID, connectionID)

	return c.delete(ctx, path, nil)
}

// dropEmptyAddresses removes empty strings from the address lists. For a
// cluster without DNS, the API puts the public IP of each node in the list,
// also when the node has none, for example in a private cluster.
func dropEmptyAddresses(c *model.ClusterConnectionInformation) {
	for i := range c.Datacenters {
		dc := &c.Datacenters[i]

		dc.PublicIP = nonempty(dc.PublicIP)
		dc.PrivateIP = nonempty(dc.PrivateIP)
		dc.DNS = nonempty(dc.DNS)
	}
}

func nonempty(s []string) (f []string) {
	for _, s := range s {
		if s != "" {
			f = append(f, s)
		}
	}

	return f
}
