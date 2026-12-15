package provider

import (
	"maps"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
)

// TestAccScyllaDBCloudVectorSearch_basicAWS adds vector search nodes to a
// cluster, imports them, changes their number and type in place, and removes
// them. The cluster stays the same in each step.
func TestAccScyllaDBCloudVectorSearch_basicAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("vector-search")
	clusterOnly := testAccAWSClusterVars(resourceName)

	const (
		clusterAddr = "scylladbcloud_cluster.test"
		addr        = "scylladbcloud_vector_search.test[0]"
	)
	var clusterID, dcID int64

	// withVectorSearch sets the vector_search variable of
	// testdata/cluster/companions.tf.
	withVectorSearch := func(nodeCount int, nodeType string) config.Variables {
		vars := maps.Clone(clusterOnly)
		vars["vector_search"] = config.ObjectVariable(map[string]config.Variable{
			"node_count": config.IntegerVariable(nodeCount),
			"node_type":  config.StringVariable(nodeType),
		})
		return vars
	}
	vectorSearchChecks := func(nodeCount int, nodeType string) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue(addr, tfjsonpath.New("node_count"), knownvalue.Int32Exact(int32(nodeCount))),
			statecheck.ExpectKnownValue(addr, tfjsonpath.New("node_type"), knownvalue.StringExact(nodeType)),
			statecheck.CompareValuePairs(
				addr, tfjsonpath.New("datacenter"),
				clusterAddr, tfjsonpath.New("datacenter"),
				compare.ValuesSame(),
			),
		}
	}
	created, resized := withVectorSearch(1, "t4g.medium"), withVectorSearch(2, "r7g.medium")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				ConfigDirectory:   testAccClusterDir,
				ConfigVariables:   created,
				ConfigStateChecks: vectorSearchChecks(1, "t4g.medium"),
				Check: resource.ComposeTestCheckFunc(
					testAccStoreID(addr, "cluster_id", &clusterID),
					testAccStoreID(addr, "datacenter_id", &dcID),
				),
			},
			testAccImportStep(testAccClusterDir, created, addr),
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: resized,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(clusterAddr, plancheck.ResourceActionNoop),
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				ConfigStateChecks: vectorSearchChecks(2, "r7g.medium"),
			},
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: clusterOnly,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(clusterAddr, plancheck.ResourceActionNoop),
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroy),
					},
				},
				Check: acctest.CheckVectorSearchDeleted(t, &clusterID, &dcID),
			},
		},
	})
}
