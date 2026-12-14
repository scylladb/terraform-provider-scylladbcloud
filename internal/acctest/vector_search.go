package acctest

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// CheckVectorSearchDeleted returns a check that fails while the datacenter
// *dcID of the cluster *clusterID has a vector search node that is not
// DELETED. An earlier step sets the IDs. The destroy waits until the delete
// is complete, so the check reads the nodes one time.
func CheckVectorSearchDeleted(t testing.TB, clusterID, dcID *int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := sharedClient()
		if err != nil {
			return err
		}
		vs, err := c.GetVectorSearch(t.Context(), *clusterID, *dcID)
		if err != nil {
			return fmt.Errorf("cannot confirm that the vector search nodes of datacenter %d are deleted: %w", *dcID, err)
		}
		if vs.HasNodes() {
			return fmt.Errorf("datacenter %d of cluster %d still has vector search nodes that are not DELETED", *dcID, *clusterID)
		}
		return nil
	}
}
