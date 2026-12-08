package model

// ConnectionError tells why a connection failed. The API sets it only when
// the connection is FAILED and the API knows the cause.
type ConnectionError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ConnectionData holds the type-specific fields of a connection that the
// provider reads. It has AWS PrivateLink fields only.
type ConnectionData struct {
	AllowedPrincipals        []string `json:"allowedPrincipals,omitempty"`
	TLS                      *bool    `json:"tls,omitempty"`
	ProxyProtocolV2          *bool    `json:"proxyProtocolV2,omitempty"`
	ServiceName              string   `json:"serviceName,omitempty"`
	PrivateDNSName           string   `json:"privateDnsName,omitempty"`
	ClientRoutesConnectionID string   `json:"clientRoutesConnectionId,omitempty"`
}

// ConnectionSettings holds the fields the provider sends, for AWS
// PrivateLink only. It is separate from ConnectionData because the API
// refuses read-only fields on create, and an old proxyProtocolV2 value in an
// update changes the connection's protocol.
type ConnectionSettings struct {
	// AllowedPrincipals is sent only when the list is not empty, because the
	// API refuses this key for other connection types. An update without the
	// key keeps the current principals, so an empty list changes nothing.
	// Send at least one.
	AllowedPrincipals []string `json:"allowedPrincipals,omitempty"`
	TLS               *bool    `json:"tls,omitempty"`
}

// Connection is a cluster connection as the API answers it.
type Connection struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// ClusterDCID is a datacenter of the requested cluster in the connection's
	// region, also when another cluster created the connection.
	ClusterDCID int64            `json:"clusterDcid"`
	Type        string           `json:"type"`
	Status      string           `json:"status"`
	Data        ConnectionData   `json:"data"`
	Error       *ConnectionError `json:"error"`
}

// ConnectionCreate is the body of a create request.
type ConnectionCreate struct {
	Name string `json:"name"`
	// The API uses the key clusterDcId in requests and clusterDcid in answers.
	ClusterDCID int64              `json:"clusterDcId"`
	Type        string             `json:"type"`
	Data        ConnectionSettings `json:"data"`
}

// ConnectionPatch is the body of an update request. An empty Name or a nil
// Data leaves that part unchanged.
type ConnectionPatch struct {
	Name string              `json:"name,omitempty"`
	Data *ConnectionSettings `json:"data,omitempty"`
}
