package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// TestAccScyllaDBCloudCluster_clientEncryptionModeAWS creates a cluster with
// client_encryption_mode set, which the create request cannot carry, and then
// changes it in place. Each change restarts the nodes one by one, which takes
// about 20 minutes. The acceptance workflow runs this test in its own process
// and selects it by name: change SLOW_TEST in acceptance.yml when you rename
// it.
func TestAccScyllaDBCloudCluster_clientEncryptionModeAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	name := acctest.RandomName("client-enc")
	var cluster model.Cluster
	clusterID := statecheck.CompareValue(compare.ValuesSame())

	step := func(mode, apiMode string, planChecks ...plancheck.PlanCheck) resource.TestStep {
		vars := testAccAWSClusterVars(name)
		vars["cidr_block"] = config.StringVariable(acctest.SlowTestClusterCIDR)
		vars["client_encryption_mode"] = config.StringVariable(mode)
		return resource.TestStep{
			ConfigDirectory:  testAccClusterDir,
			ConfigVariables:  vars,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: planChecks},
			ConfigStateChecks: []statecheck.StateCheck{
				clusterID.AddStateValue("scylladbcloud_cluster.test", tfjsonpath.New("cluster_id")),
				statecheck.ExpectKnownValue("scylladbcloud_cluster.test", tfjsonpath.New("client_encryption_mode"), knownvalue.StringExact(mode)),
			},
			Check: resource.ComposeTestCheckFunc(
				acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				func(*terraform.State) error {
					if cluster.EncryptionMode != apiMode {
						return fmt.Errorf("expected the encryption mode %q in the API, got %q", apiMode, cluster.EncryptionMode)
					}
					return nil
				},
			),
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			step("required", "encrypted"),
			step("optional", "both",
				plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionUpdate),
				testAccExpectOnlyChanged("scylladbcloud_cluster.test", "client_encryption_mode"),
			),
		},
	})
}
