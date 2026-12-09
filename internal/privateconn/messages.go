package privateconn

import (
	"fmt"
	"strings"
)

func errE01(name string, clusterID int64, names []string) error {
	return fmt.Errorf(
		"datacenter %q was not found in cluster %d; its ACTIVE datacenters are: %s. "+
			"Use scylladbcloud_cluster.<name>.datacenter or the name shown in the ScyllaDB Cloud console",
		name,
		clusterID,
		strings.Join(names, ", "),
	)
}

func errE01c(k Kind, name string, clusterID int64, dcCloud string) error {
	return fmt.Errorf(
		"%s needs a datacenter on %s, and datacenter %s of cluster %d runs on %s",
		k.ResourceType,
		k.Cloud,
		name,
		clusterID,
		dcCloud,
	)
}

func errE40(id string) error {
	return fmt.Errorf("import ID must be <cluster_id>/<connection_id>, for example 123/45; got %q", id)
}

func errDatacenterNotActive(clusterID, dcID int64) error {
	return fmt.Errorf("datacenter ID %d of cluster %d is not ACTIVE yet; retry the import when it is", dcID, clusterID)
}
