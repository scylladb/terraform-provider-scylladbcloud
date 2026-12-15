package model

// VectorSearchRequest is the body of the install and of the resize of the
// vector search nodes of a datacenter.
type VectorSearchRequest struct {
	// NodeCount is the number of nodes in the datacenter. The API spreads
	// them evenly across the racks.
	NodeCount int `json:"nodeCount"`
	// InstanceTypeID is the ID of an instance type that the API lists with
	// the target VECTOR_SEARCH.
	InstanceTypeID int64 `json:"defaultInstanceTypeId"`
}

// DatacenterVectorSearch is the vector search part of a datacenter in the
// cluster details.
type DatacenterVectorSearch struct {
	// Enabled is true from the install request until a delete completes,
	// also when the datacenter has no nodes.
	Enabled bool `json:"enabled"`
}

// VectorSearch is the vector search deployment of a datacenter.
type VectorSearch struct {
	// Status is HEALTHY, DEGRADED, UNHEALTHY or UNKNOWN.
	Status            string                 `json:"status"`
	AvailabilityZones []VectorSearchZoneInfo `json:"availabilityZones"`
}

// VectorSearchZoneInfo has the vector search nodes of one rack.
type VectorSearchZoneInfo struct {
	AZID     string             `json:"azid"`
	RackName string             `json:"rackName"`
	Nodes    []VectorSearchNode `json:"nodes"`
}

// VectorSearchNode is one vector search node. The API also lists the nodes
// that are DELETED.
type VectorSearchNode struct {
	ID             int64 `json:"id"`
	InstanceTypeID int64 `json:"instanceTypeId"`
	// Status is ACTIVE, INACTIVE, PENDING_DELETE, DELETED or QUEUED.
	Status string `json:"status"`
}

// HasNodes reports whether a node is not DELETED.
func (v VectorSearch) HasNodes() bool {
	for _, z := range v.AvailabilityZones {
		for _, n := range z.Nodes {
			if n.Status != "DELETED" {
				return true
			}
		}
	}
	return false
}

// ActiveNodes returns the nodes with the status ACTIVE.
func (v VectorSearch) ActiveNodes() []VectorSearchNode {
	var nodes []VectorSearchNode
	for _, z := range v.AvailabilityZones {
		for _, n := range z.Nodes {
			if n.Status == "ACTIVE" {
				nodes = append(nodes, n)
			}
		}
	}
	return nodes
}
