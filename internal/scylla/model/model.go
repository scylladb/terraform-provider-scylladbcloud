package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type CloudProvider struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	RootAccountID string `json:"rootAccountID"`
}

// Account is the account of the API token, with the role of the token user
// in it.
type Account struct {
	AccountID     int64  `json:"accountId"`
	Name          string `json:"name"`
	AccountStatus string `json:"accountStatus"`
	Role          string `json:"role"`
}

type CloudAccount struct {
	ID              int64  `json:"id"`
	CloudProviderID int64  `json:"cloudProviderId"`
	Owner           string `json:"owner"`
	State           string `json:"state"`
	Properties      struct {
		// ExternalID is the AWS account ID or, despite its JSON name, the
		// GCP project. The API sends it only for a customer account.
		ExternalID string `json:"awsAccountId"`
	} `json:"properties"`
}

// IsBYOA reports whether the cloud account belongs to the customer and not
// to ScyllaDB.
func (ca CloudAccount) IsBYOA() bool {
	return ca.Owner != "Scylla"
}

// FindScyllaCloudAccount returns the active Scylla-owned cloud account
// for the given cloud provider ID, or nil if none is found.
func FindScyllaCloudAccount(accounts []CloudAccount, cloudProviderID int64) *CloudAccount {
	for _, ca := range accounts {
		if ca.CloudProviderID == cloudProviderID && !ca.IsBYOA() && ca.State == "ACTIVE" {
			return &ca
		}
	}
	return nil
}

type CloudProviders struct {
	CloudProviders []CloudProvider `json:"cloudProviders"`
}

type ScyllaVersion struct {
	ID          int64  `json:"id"`
	Version     string `json:"version"`
	Description string `json:"description"`
	NewCluster  string `json:"newCluster"`
}

type ScyllaVersions struct {
	DefaultScyllaVersionID int64           `json:"defaultScyllaVersionId"`
	ScyllaVersions         []ScyllaVersion `json:"scyllaVersions"`
}

type CloudProviderRegion struct {
	ID                          int64       `json:"id"`
	ExternalID                  string      `json:"externalId"`
	CloudProviderID             int64       `json:"cloudProviderId"`
	Name                        string      `json:"name"`
	DatacenterName              string      `json:"dcName"`
	FullName                    string      `json:"fullName"`
	Continent                   string      `json:"continent"`
	BackupStorageGBCost         json.Number `json:"backupStorageGBCost"`
	TrafficSameRegionInGBCost   json.Number `json:"trafficSameRegionInGBCost"`
	TrafficSameRegionOutGBCost  json.Number `json:"trafficSameRegionOutGBCost"`
	TrafficCrossRegionOutGBCost json.Number `json:"trafficCrossRegionOutGBCost"`
	TrafficInternetOutGBCost    json.Number `json:"trafficInternetOutGBCost"`
}

type CloudProviderInstance struct {
	ID                          int64       `json:"id"`
	ExternalID                  string      `json:"externalId"`
	CloudProviderID             int64       `json:"cloudProviderId"`
	GroupDefault                bool        `json:"groupDefault"`
	DisplayOrder                int64       `json:"displayOrder"`
	Memory                      int64       `json:"memory"`
	LocalDiskCount              int64       `json:"localDiskCount"`
	TotalStorage                int64       `json:"totalStorage"`
	CPUCount                    int64       `json:"cpuCount"`
	NetworkSpeed                int64       `json:"networkSpeed"`
	ExternalStorageNetworkSpeed int64       `json:"externalStorageNetworkSpeed"`
	CostPerHour                 json.Number `json:"costPerHour"`
	LicenseCostOnDemandPerHour  json.Number `json:"licenseCostOnDemandPerHour"`
	SubscriptionCostHourly      json.Number `json:"subscriptionCostHourly"`
	InstanceCostHourly          json.Number `json:"instanceCostHourly"`
	Family                      string      `json:"instanceFamily"`
	FreeTier                    bool        `json:"freeTier"`
}

type CloudProviderRegions struct {
	DefaultRegionID   int64                   `json:"defaultRegionId"`
	DefaultInstanceID int64                   `json:"defaultInstanceId"`
	Regions           []CloudProviderRegion   `json:"regions"`
	Instances         []CloudProviderInstance `json:"instances"`
}

type CloudProviderInstances struct {
	DefaultInstanceID int64                   `json:"defaultInstanceId"`
	Instances         []CloudProviderInstance `json:"instances"`
}

type ClusterRequest struct {
	ID                  int64  `json:"id"`
	RequestType         string `json:"requestType"`
	AccountID           int64  `json:"accountID"`
	UserID              int64  `json:"userID"`
	Version             int64  `json:"version"`
	RequestBody         string `json:"requestBody"`
	ProgressPercent     int64  `json:"progressPercent"`
	ProgressDescription string `json:"progressDescription"`
	ClusterID           int64  `json:"clusterID"`
	Status              string `json:"status"`
}

func (r ClusterRequest) Completed() bool { return strings.EqualFold(r.Status, "COMPLETED") }

func (r ClusterRequest) Failed() bool { return strings.EqualFold(r.Status, "FAILED") }

// Open reports whether the request is QUEUED or IN_PROGRESS.
func (r ClusterRequest) Open() bool {
	return strings.EqualFold(r.Status, "QUEUED") || strings.EqualFold(r.Status, "IN_PROGRESS")
}

// NotAutomated reports whether the API sent the request to support instead
// of doing it.
func (r ClusterRequest) NotAutomated() bool { return strings.EqualFold(r.Status, "NOT_AUTOMATED") }

// Cancelled reports whether the request was cancelled.
func (r ClusterRequest) Cancelled() bool { return strings.EqualFold(r.Status, "CANCELLED") }

// Ended reports whether the request has an end status.
func (r ClusterRequest) Ended() bool {
	return r.Completed() || r.Failed() || r.NotAutomated() || r.Cancelled()
}

// Err returns nil for a completed request, else an error with the status of
// the request. Use it only on an ended request.
func (r ClusterRequest) Err() error {
	switch {
	case r.Completed():
		return nil
	case r.Failed():
		return fmt.Errorf("cluster request ID %d failed (%s at %d%%): %s",
			r.ID, r.RequestType, r.ProgressPercent, r.ProgressDescription)
	}
	err := fmt.Errorf("cluster request ID %d ended with status %s (%s at %d%%)",
		r.ID, r.Status, r.RequestType, r.ProgressPercent)
	if r.ProgressDescription != "" {
		return fmt.Errorf("%w: %s", err, r.ProgressDescription)
	}
	return err
}

// ManualProcessingReason returns the reason why the API sent a resize
// request to support, or "" if the request body does not give one.
func (r ClusterRequest) ManualProcessingReason() string {
	var b struct {
		Reason string `json:"manual_processing_reason"`
	}
	_ = json.Unmarshal([]byte(r.RequestBody), &b)
	return b.Reason
}

// TargetNodes returns the number of nodes that a resize request asks for in
// datacenter dcID, or 0 if the request body does not give it.
func (r ClusterRequest) TargetNodes(dcID int64) int {
	var b struct {
		Topology struct {
			Target struct {
				Datacenters []struct {
					ID    int64 `json:"id"`
					Racks []struct {
						Instances []struct {
							Amount int `json:"amount"`
						} `json:"instances"`
					} `json:"racks"`
				} `json:"datacenters"`
			} `json:"target"`
		} `json:"topology"`
	}
	_ = json.Unmarshal([]byte(r.RequestBody), &b)

	n := 0
	for _, dc := range b.Topology.Target.Datacenters {
		if dc.ID != dcID {
			continue
		}
		for _, rack := range dc.Racks {
			for _, i := range rack.Instances {
				n += i.Amount
			}
		}
	}
	return n
}

// Encryption-at-rest key providers. The scylla-prefixed ones denote a
// service-managed key, the bare ones a customer-managed key created in the
// ScyllaDB Cloud portal.
const (
	EncryptionProviderScyllaAWS = "scylla-aws"
	EncryptionProviderScyllaGCP = "scylla-gcp"
	EncryptionProviderAWS       = "aws"
	EncryptionProviderGCP       = "gcp"
)

// EncryptionAtRest is the database-level encryption-at-rest configuration of a
// cluster. It can only be set when the cluster is created; the API exposes no
// way to change it afterwards. It is omitted from cluster responses when the
// cluster does not use encryption at rest.
type EncryptionAtRest struct {
	Provider string `json:"provider,omitempty"`
	KeyID    string `json:"keyId,omitempty"`
}

type ClusterCreateRequest struct {
	AccountCredentialID      int64             `json:"accountCredentialId,omitempty"`
	AlternatorWriteIsolation string            `json:"alternatorWriteIsolation,omitempty"`
	AvailabilityZoneIDs      []string          `json:"availabilityZoneIdsOverride,omitempty"`
	BroadcastType            string            `json:"broadcastType,omitempty"`
	CidrBlock                string            `json:"cidrBlock,omitempty"`
	CloudProviderID          int64             `json:"cloudProviderId,omitempty"`
	EncryptionAtRest         *EncryptionAtRest `json:"encryptionAtRest,omitempty"`
	InstanceID               int64             `json:"instanceId,omitempty"`
	RegionID                 int64             `json:"regionId,omitempty"`
	Scaling                  *Scaling          `json:"scaling,omitempty"`
	EnableDNSAssociation     bool              `json:"enableDnsAssociation"`
	AllowedIPs               []string          `json:"allowedIPs,omitempty"`
	FreeTier                 bool              `json:"freeTier"`
	JumpStart                bool              `json:"jumpStart"`
	ClusterName              string            `json:"clusterName"`
	NumberOfNodes            int64             `json:"numberOfNodes"`
	PromProxy                bool              `json:"promProxy"`
	ReplicationFactor        int64             `json:"replicationFactor"`
	ScyllaVersionID          int64             `json:"scyllaVersionId,omitempty"`
	UserAPIInterface         string            `json:"userApiInterface,omitempty"`
	Provisioning             string            `json:"provisioning,omitempty"`
	ProcessingUnits          int               `json:"pu,omitempty" minimum:"1" maximum:"1000" default:"1"`
	Expiration               string            `json:"expiration,omitempty" example:"12"`
	Placement                string            `json:"placement,omitempty"`
}

type Cluster struct {
	ID                  int64                `json:"id"`
	AccountID           int64                `json:"accountId"`
	ClusterName         string               `json:"clusterName"`
	Status              string               `json:"status"`
	InstanceID          int64                `json:"instanceId"`
	CloudProviderID     int64                `json:"cloudProviderId"`
	ScyllaVersionID     int64                `json:"scyllaVersionId"`
	UserAPIInterface    string               `json:"userApiInterface"`
	PricingModel        int64                `json:"pricingModel"`
	MaxAllowedCIDRRange int64                `json:"maxAllowedCidrRange"`
	DNS                 bool                 `json:"dns"`
	CloudProvider       *CloudProvider       `json:"cloudProvider"`
	ScyllaVersion       *ScyllaVersion       `json:"scyllaVersion"`
	Region              *CloudProviderRegion `json:"region"`
	Datacenter          *Datacenter          `json:"dc"`

	ReplicationFactor        int64        `json:"replicationFactor,omitempty"`
	BroadcastType            string       `json:"broadcastType,omitempty"`
	GrafanaURL               string       `json:"grafanaUrl,omitempty"`
	ClientIP                 string       `json:"clientIp,omitempty"`
	CreatedAt                string       `json:"createdAt,omitempty"`
	PromProxyEnabled         bool         `json:"promProxyEnabled,omitempty"`
	AllowedIPs               []AllowedIP  `json:"allowedIps,omitempty"`
	Datacenters              []Datacenter `json:"dataCenters,omitempty"`
	Nodes                    []Node       `json:"nodes,omitempty"`
	VPCList                  []VPC        `json:"vpcList,omitempty"`
	VPCPeeringList           []VPCPeering `json:"vpcPeeringList,omitempty"`
	AlternatorWriteIsolation string       `json:"alternatorWriteIsolation,omitempty"`

	// EncryptionMode is the client-to-node encryption mode: "encrypted" (TLS
	// only), "both" (TLS and plaintext) or "unencrypted" (plaintext only).
	EncryptionMode string `json:"encryptionMode,omitempty"`

	// EncryptionAtRest is absent when the cluster does not use encryption at
	// rest; its presence is the status signal.
	EncryptionAtRest *EncryptionAtRest `json:"encryptionAtRest,omitempty"`
}

// ClusterNetwork is the network data of a cluster.
type ClusterNetwork struct {
	BroadcastType string `json:"broadcastType"`
	Datacenters   []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"dataCenters"`
}

// IsPrivate tells if the cluster can have VPC peerings and connections. The
// API refuses to list them for other clusters.
func (n *ClusterNetwork) IsPrivate() bool {
	return n.BroadcastType == "PRIVATE"
}

// DatacenterNames returns the names of the datacenters by their ID.
func (n *ClusterNetwork) DatacenterNames() map[int64]string {
	names := make(map[int64]string, len(n.Datacenters))
	for _, dc := range n.Datacenters {
		names[dc.ID] = dc.Name
	}
	return names
}

// CACertificate is a CA certificate that the API sends for a cluster or for
// the account. Clients use it to verify TLS (client-to-node) connections.
type CACertificate struct {
	Format  string `json:"format"`
	Content string `json:"content"`
}

// ClusterSummary is a cluster in the account cluster list. It holds only what
// the provider and the test sweeper read from the list, so a change in another
// field of the list cannot break them.
type ClusterSummary struct {
	ID          int64  `json:"id"`
	ClusterName string `json:"clusterName"`
	Status      string `json:"status"`

	// DCCount is the number of ACTIVE datacenters. The API omits it when
	// there is none.
	DCCount int `json:"dcCount"`
}

type ScalingMode string

const (
	ScalingXCloud ScalingMode = "xcloud"
)

type Scaling struct {
	Mode             ScalingMode      `json:"mode,omitempty"`
	InstanceFamilies []string         `json:"instanceFamilies,omitempty"`
	InstanceTypeIDs  []int64          `json:"instanceTypeIDs,omitempty"`
	Policies         *ScalingPolicies `json:"policies,omitempty"`
}

func (s *Scaling) Enabled() bool {
	if s == nil {
		return false
	}

	if len(s.InstanceFamilies) > 0 || len(s.InstanceTypeIDs) > 0 {
		return true
	}

	return s.Policies != nil && (s.Policies.Storage != nil || s.Policies.VCPU != nil)
}

type ScalingPolicies struct {
	Storage *ScalingStoragePolicy `json:"storage,omitempty"`
	VCPU    *ScalingVCPUPolicy    `json:"vcpu,omitempty"`
}

type ScalingStoragePolicy struct {
	Min               int64   `json:"min,omitempty"`
	TargetUtilization float64 `json:"targetUtilization,omitempty"`
}

type ScalingVCPUPolicy struct {
	Min int64 `json:"min,omitempty"`
}

type Datacenter struct {
	ID                               int64                `json:"id"`
	Name                             string               `json:"Name"`
	Status                           string               `json:"Status"`
	ClusterID                        int64                `json:"ClusterID"`
	CloudProviderID                  int64                `json:"CloudProviderID"`
	RegionID                         int64                `json:"regionID"`
	InstanceID                       int64                `json:"instanceId"`
	ReplicationFactor                int64                `json:"ReplicationFactor"`
	CIDRBlock                        string               `json:"cidrBlock"`
	AccountCloudProviderCredentialID int64                `json:"accountCloudProviderCredentialsId"`
	Scaling                          *Scaling             `json:"scaling,omitempty"`
	CloudProvider                    *CloudProvider       `json:"cloudProvider,omitempty"`
	Region                           *CloudProviderRegion `json:"region,omitempty"`
	Topology                         *Topology            `json:"Topology,omitempty"`
}

func (d Datacenter) AvailabilityZoneIDs() []string {
	if d.Topology == nil {
		return nil
	}
	var azIDs []string
	for _, rack := range d.Topology.Racks {
		azIDs = append(azIDs, rack.ZoneID)
	}
	slices.Sort(azIDs)
	return azIDs
}

// BYOAID returns the ID of the customer cloud account (BYOA) that the
// datacenter runs in, or 0 when it runs in an account of ScyllaDB. IDs below
// 1000 are accounts of ScyllaDB.
func (d Datacenter) BYOAID() int64 {
	if d.AccountCloudProviderCredentialID < 1000 {
		return 0
	}
	return d.AccountCloudProviderCredentialID
}

type Topology struct {
	Racks []Rack `json:"Racks"`
}

type Rack struct {
	Name     string `json:"Name"`
	ZoneID   string `json:"ZoneID"`
	ZoneName string `json:"ZoneName"`
}

type AllowedIP struct {
	ID        int64  `json:"id"`
	ClusterID int64  `json:"clusterId"`
	Address   string `json:"address"`
}

// NodeTypeVectorSearch is the Node.NodeType of a vector search node. Such a
// node has no status, DNS name or private IP.
const NodeTypeVectorSearch = "vector-search"

type Node struct {
	NodeType         string               `json:"nodeType"`
	BillingStartDate string               `json:"billingStartDate"`
	CloudProviderID  int64                `json:"cloudProviderID"`
	InstanceID       int64                `json:"instanceId"`
	RegionID         int64                `json:"regionID"`
	DatacenterID     int64                `json:"dcID"`
	ClusterJoinDate  string               `json:"clusterJoinDate"`
	DNS              string               `json:"dns"`
	ID               int64                `json:"id"`
	State            string               `json:"state"`
	PrivateIP        string               `json:"privateIP"`
	PublicIP         string               `json:"publicIP"`
	CloudProvider    *CloudProvider       `json:"cloudProvider"`
	Region           *CloudProviderRegion `json:"region"`
	ServiceID        int64                `json:"serviceID"`
	ServiceVersionID int64                `json:"serviceVersionID"`
	Status           string               `json:"status"`
	ZoneID           string               `json:"azId"`

	// Instance is the instance type of the node. The API sends it only
	// for an enriched cluster, and not when it cannot read it.
	Instance *CloudProviderInstance `json:"instance,omitempty"`
}

type VPC struct {
	ClusterID       int64  `json:"clusterID"`
	ID              int64  `json:"id"`
	CloudProviderID int64  `json:"cloudProviderId"`
	RegionID        int64  `json:"regionId"`
	CIDRBlock       string `json:"cidrBlock"`
}

type VPCPeeringRequest struct {
	DatacenterID int64  `json:"dcId"`
	AllowCQL     bool   `json:"allowCql"`
	VPC          string `json:"vpcId"`
	CidrBlock    string `json:"cidrBlock"`
	Owner        string `json:"ownerId"`

	// Region is the AWS region name of the peer VPC. RegionID is set only
	// for a region where ScyllaDB Cloud deploys clusters.
	Region   string `json:"region,omitempty"`
	RegionID int64  `json:"regionId,omitempty"`
}

type VPCPeering struct {
	ExternalID  string   `json:"externalId"`
	ID          int64    `json:"id"`
	NetworkName string   `json:"networkName"`
	OwnerID     string   `json:"ownerId"`
	VPCID       string   `json:"vpcId"`
	CIDRList    []string `json:"cidrList"`
	Region      string   `json:"region"`   // AWS region name, empty for GCP
	RegionID    int64    `json:"regionId"` // 0 for an AWS region without clusters
	ProjectID   string   `json:"projectID"`
	Status      string   `json:"status"`
	ExpiresAt   string   `json:"expiresAt"`
	AllowCQL    bool     `json:"allowCql"`

	// DatacenterID is a datacenter in the region of an AWS peering, or any
	// datacenter of the cluster for GCP.
	DatacenterID int64 `json:"dcId"`
}

func (vp *VPCPeering) NetworkLink() string {
	return "projects/" + vp.ProjectID + "/global/networks/" + vp.NetworkName
}

type ClusterConnectionCreateRequest struct {
	Name        string            `json:"name"`
	CIDRList    []string          `json:"cidrList"`
	ClusterDCID int64             `json:"clusterDCID"`
	Data        map[string]string `json:"data"`
	Type        string            `json:"type"`
}

type ClusterConnectionUpdateRequest struct {
	Name     string   `json:"name"`
	CIDRList []string `json:"cidrList"`
	Status   string   `json:"status"`
}

// ClusterConnectionRecreateRequest is the body of a PUT. The API sets the
// connection to the values of the body. Only an empty CIDRList of a VPC
// peering keeps the old list.
type ClusterConnectionRecreateRequest struct {
	Name     string            `json:"name"`
	CIDRList []string          `json:"cidrList"`
	Data     map[string]string `json:"data"`
	Status   string            `json:"status"`
}

// ConnectionValues is the data of a connection of any type. Private
// connections have lists and booleans in it: such a value is its JSON text.
type ConnectionValues map[string]string

func (v *ConnectionValues) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}

	*v = make(ConnectionValues, len(raw))
	for key, value := range raw {
		var s string
		if err := json.Unmarshal(value, &s); err != nil {
			s = string(value)
		}
		(*v)[key] = s
	}
	return nil
}

type ClusterConnection struct {
	ID                int64             `json:"id"`
	Name              string            `json:"name"`
	ExternalID        string            `json:"externalId"`
	AwaitingData      map[string]string `json:"awaitingData"`
	AwaitingForClient bool              `json:"awaitingForClient"`
	CIDRList          []string          `json:"cidrList"`
	ClusterDCID       int64             `json:"clusterDCID"`
	ClusterVPCID      int64             `json:"clusterVPCID"`
	ClusterID         int64             `json:"clusterId"`
	Data              ConnectionValues  `json:"data"`
	Stage             string            `json:"stage"`
	StageMessage      string            `json:"stageMessage"`
	Status            string            `json:"status"`
	Type              string            `json:"type"`
}

type ClusterConnectionInformation struct {
	BroadcastType string `json:"broadcastType"`
	Credentials   struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"credentials"`
	Datacenters []DatacenterConnection `json:"connectDataCenters"`
}

type DatacenterConnection struct {
	Name      string   `json:"dcName"`
	PublicIP  []string `json:"publicIPs"`
	PrivateIP []string `json:"privateIPs"`
	DNS       []string `json:"dns"`
}

type ClusterDetails struct {
	Cluster Cluster `json:"cluster"`
}

func NodesByStatus(n []Node, status string) (f []Node) {
	for i := range n {
		if strings.EqualFold(n[i].Status, status) {
			f = append(f, n[i])
		}
	}
	return f
}

func NodesPrivateIPs(n []Node) []string {
	ips := make([]string, 0, len(n))
	for i := range n {
		if n[i].NodeType != NodeTypeVectorSearch {
			ips = append(ips, n[i].PrivateIP)
		}
	}
	return ips
}

// NodesDNSNames skips the nodes without a DNS name. The API gives a DNS name
// only to some nodes of a datacenter.
func NodesDNSNames(n []Node) []string {
	dns := make([]string, 0, len(n))
	for i := range n {
		if n[i].NodeType != NodeTypeVectorSearch && n[i].DNS != "" {
			dns = append(dns, n[i].DNS)
		}
	}
	return dns
}

type Datacenters struct {
	Datacenters []Datacenter `json:"dataCenters"`
}

type Stack struct {
	RequestType        string         `json:"RequestType"`
	RequestID          string         `json:"RequestId"`
	ResourceProperties map[string]any `json:"ResourceProperties"`
}
