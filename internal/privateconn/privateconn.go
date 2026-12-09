// Package privateconn holds the code that private connection resources share.
package privateconn

// Kind describes the connection type that a resource manages.
type Kind struct {
	// ResourceType is the Terraform resource type that the error texts name,
	// such as "scylladbcloud_aws_private_link".
	ResourceType string
	// Cloud is the cloud that the datacenter of a connection must run on,
	// such as "AWS", compared with Datacenter.CloudProvider.Name ignoring case.
	Cloud string
}
