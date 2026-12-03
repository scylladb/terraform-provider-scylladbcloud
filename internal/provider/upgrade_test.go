package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
)

var (
	testAccClusterLastReleaseDir       = config.StaticDirectory("testdata/cluster_last_release")
	testAccClusterXCloudLastReleaseDir = config.StaticDirectory("testdata/cluster_xcloud_last_release")
)

// testAccStateValue is an attribute that must not change in the upgrade.
type testAccStateValue struct {
	addr string
	path tfjsonpath.Path
}

// testAccUpgradeSteps returns the steps of an upgrade test. The first step
// applies lastDir with the last release. The second step plans dir with the
// local build. Both steps use vars. The plan must be empty, and each
// attribute in same must keep its value.
func testAccUpgradeSteps(lastDir, dir config.TestStepConfigFunc, vars config.Variables, same []testAccStateValue) []resource.TestStep {
	before := make([]statecheck.StateCheck, len(same))
	after := make([]statecheck.StateCheck, len(same))
	for i, v := range same {
		c := statecheck.CompareValue(compare.ValuesSame())
		before[i] = c.AddStateValue(v.addr, v.path)
		after[i] = c.AddStateValue(v.addr, v.path)
	}

	return []resource.TestStep{
		{
			ConfigDirectory:   lastDir,
			ConfigVariables:   vars,
			ConfigStateChecks: before,
		},
		{
			ProtoV5ProviderFactories: protoV5ProviderFactories,
			ConfigDirectory:          dir,
			ConfigVariables:          vars,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				},
			},
			ConfigStateChecks: after,
		},
	}
}

// TestAccScyllaDBCloudCluster_upgradeAWS checks that a user who upgrades
// from the last release sees "No changes" for a Standard cluster, an
// allowlist rule and the cql_auth data source. With the variables of
// acctest.AWSPeerVPC set, it also checks a VPC peering. With the variables
// of acctest.AWSTransitGateway set, it also checks a cluster connection.
//
// The test does not cover these resources and data sources:
//   - scylladbcloud_serverless_cluster and scylladbcloud_serverless_bundle
//     are deprecated.
//   - scylladbcloud_stack works only with the token of a generated template.
func TestAccScyllaDBCloudCluster_upgradeAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	vars := testAccAWSClusterVars(acctest.RandomName("upgrade-aws"))
	vars["scylla_version"] = config.StringVariable(testAccScyllaVersion)
	vars["availability_zone_ids"] = config.SetVariable(
		config.StringVariable("use1-az2"),
		config.StringVariable("use1-az4"),
		config.StringVariable("use1-az6"),
	)
	vars["allowlist_cidr"] = config.StringVariable("192.0.2.0/24")
	vars["read_cql_auth"] = config.BoolVariable(true)

	same := []testAccStateValue{
		{"scylladbcloud_cluster.test", tfjsonpath.New("id")},
		{"scylladbcloud_allowlist_rule.test[0]", tfjsonpath.New("rule_id")},
		{"data.scylladbcloud_cql_auth.test[0]", tfjsonpath.New("username")},
	}
	if vpcID, accountID, cidr, ok := acctest.AWSPeerVPC(); ok {
		acctest.RequireOutsideClusterCIDRs(t, "TEST_SCYLLADB_CLOUD_PEER_CIDR", cidr)
		vars["peer"] = testAccPeerVar(vpcID, accountID, cidr)
		same = append(same, testAccStateValue{"scylladbcloud_vpc_peering.test[0]", tfjsonpath.New("connection_id")})
	}
	if tgwID, ramARN, cidr, ok := acctest.AWSTransitGateway(); ok {
		acctest.RequireOutsideClusterCIDRs(t, "TEST_SCYLLADB_CLOUD_TGW_CIDR", cidr)
		vars["tgw"] = testAccTGWVar(tgwID, ramARN, cidr)
		same = append(same,
			testAccStateValue{"scylladbcloud_cluster_connection.test[0]", tfjsonpath.New("id")},
			testAccStateValue{"scylladbcloud_cluster_connection.test[0]", tfjsonpath.New("external_id")},
		)
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { acctest.PreCheck(t) },
		CheckDestroy: acctest.CheckClusterDestroyed(t),
		Steps:        testAccUpgradeSteps(testAccClusterLastReleaseDir, testAccClusterDir, vars, same),
	})
}

// TestAccScyllaDBCloudCluster_upgradeXCloudAWS is
// TestAccScyllaDBCloudCluster_upgradeAWS for an X Cloud cluster, which has
// the scaling block instead of node_type and min_nodes.
func TestAccScyllaDBCloudCluster_upgradeXCloudAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	vars := testAccClusterNameVars(acctest.RandomName("upgrade-xcloud-aws"))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { acctest.PreCheck(t) },
		CheckDestroy: acctest.CheckClusterDestroyed(t),
		Steps: testAccUpgradeSteps(testAccClusterXCloudLastReleaseDir, testAccClusterXCloudDir, vars, []testAccStateValue{
			{"scylladbcloud_cluster.test", tfjsonpath.New("id")},
		}),
	})
}
