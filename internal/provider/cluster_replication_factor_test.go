package provider

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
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

// testAccCheckClusterReplicationFactor checks the replication factor that the
// API reports, not only the value in state.
func testAccCheckClusterReplicationFactor(cluster *model.Cluster, want int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if cluster.ReplicationFactor != want {
			return fmt.Errorf("expected replication factor %d from the API, got %d", want, cluster.ReplicationFactor)
		}
		return nil
	}
}

func TestAccScyllaDBCloudCluster_replicationFactorAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("rf-aws")

	var cluster model.Cluster

	clusterIDCompare := statecheck.CompareValue(compare.ValuesSame())

	vars := func(minNodes int) config.Variables {
		v := testAccAWSClusterVars(resourceName)
		v["min_nodes"] = config.IntegerVariable(minNodes)
		v["replication_factor"] = config.IntegerVariable(2)
		return v
	}

	tooManyZones := vars(6)
	tooManyZones["availability_zone_ids"] = config.SetVariable(
		config.StringVariable("use1-az2"),
		config.StringVariable("use1-az4"),
		config.StringVariable("use1-az6"),
	)

	create := resource.TestStep{
		// 4 is not a multiple of 3, so the plan checks min_nodes against the
		// configured replication factor. ScyllaDB Cloud creates no Standard
		// cluster with fewer than 3 nodes.
		ConfigDirectory: testAccClusterDir,
		ConfigVariables: vars(4),
		ConfigStateChecks: []statecheck.StateCheck{
			clusterIDCompare.AddStateValue(
				"scylladbcloud_cluster.test",
				tfjsonpath.New("cluster_id"),
			),
			statecheck.ExpectKnownValue(
				"scylladbcloud_cluster.test",
				tfjsonpath.New("replication_factor"),
				knownvalue.Int64Exact(2),
			),
			statecheck.ExpectKnownValue(
				"scylladbcloud_cluster.test",
				tfjsonpath.New("node_count"),
				knownvalue.Int64Exact(4),
			),
		},
		Check: resource.ComposeTestCheckFunc(
			acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
			testAccCheckClusterReplicationFactor(&cluster, 2),
		),
	}

	afterImport := []resource.TestStep{
		{
			// A scale-out keeps the same number of nodes in each rack.
			ConfigDirectory: testAccClusterDir,
			ConfigVariables: vars(6),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionUpdate),
				},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				clusterIDCompare.AddStateValue(
					"scylladbcloud_cluster.test",
					tfjsonpath.New("cluster_id"),
				),
				statecheck.ExpectKnownValue(
					"scylladbcloud_cluster.test",
					tfjsonpath.New("node_count"),
					knownvalue.Int64Exact(6),
				),
			},
		},
		{
			ConfigDirectory: testAccClusterDir,
			ConfigVariables: vars(5),
			PlanOnly:        true,
			ExpectError:     regexp.MustCompile(`min_nodes must be a multiple of replication_factor \(2\), got 5`),
		},
		{
			ConfigDirectory: testAccClusterDir,
			ConfigVariables: tooManyZones,
			PlanOnly:        true,
			ExpectError:     regexp.MustCompile(`availability_zone_ids must have at most replication_factor \(2\) zones, got 3`),
		},
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		TerraformVersionChecks:   testAccImportBlockVersion,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		// The import comes before the scale-out. The read at the end of a
		// resize can miss the private IPs of the new nodes, and an import
		// then finds more.
		Steps: slices.Concat(
			[]resource.TestStep{create},
			testAccClusterImportSteps(testAccClusterDir, vars(4)),
			afterImport,
		),
	})
}

// TestAccScyllaDBCloudCluster_replicationFactorFourZonesAWS creates a cluster
// with more than three racks, each in its own zone. ScyllaDB Cloud accepts up
// to six.
func TestAccScyllaDBCloudCluster_replicationFactorFourZonesAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("rf4-aws")

	var cluster model.Cluster

	vars := testAccAWSClusterVars(resourceName)
	vars["min_nodes"] = config.IntegerVariable(4)
	vars["replication_factor"] = config.IntegerVariable(4)
	vars["cidr_block"] = config.StringVariable("10.0.0.0/23")
	vars["availability_zone_ids"] = config.SetVariable(
		config.StringVariable("use1-az1"),
		config.StringVariable("use1-az2"),
		config.StringVariable("use1-az4"),
		config.StringVariable("use1-az6"),
	)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: vars,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("replication_factor"),
						knownvalue.Int64Exact(4),
					),
					// A read returns every configured zone, so the next plan
					// does not replace the cluster.
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("availability_zone_ids"),
						knownvalue.SetExact([]knownvalue.Check{
							knownvalue.StringExact("use1-az1"),
							knownvalue.StringExact("use1-az2"),
							knownvalue.StringExact("use1-az4"),
							knownvalue.StringExact("use1-az6"),
						}),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
					testAccCheckClusterReplicationFactor(&cluster, 4),
				),
			},
		},
	})
}

func TestAccScyllaDBCloudCluster_replicationFactorXCloudAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("rf-xcloud-aws")

	var cluster model.Cluster

	vars := config.Variables{
		"name":               config.StringVariable(resourceName),
		"replication_factor": config.IntegerVariable(2),
		// One zone for each rack.
		"availability_zone_ids": config.SetVariable(
			config.StringVariable("use1-az2"),
			config.StringVariable("use1-az4"),
		),
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		TerraformVersionChecks:   testAccImportBlockVersion,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: append([]resource.TestStep{
			{
				ConfigDirectory: testAccClusterXCloudDir,
				ConfigVariables: vars,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("replication_factor"),
						knownvalue.Int64Exact(2),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
					testAccCheckClusterReplicationFactor(&cluster, 2),
				),
			},
		}, testAccClusterImportSteps(testAccClusterXCloudDir, vars)...),
	})
}

// TestAccScyllaDBCloudCluster_replicationFactorUpgrade checks that adding
// replication_factor is backward compatible. 1.13 has no such attribute, so
// its state is the state every current user has.
func TestAccScyllaDBCloudCluster_replicationFactorUpgrade(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("rf-upgrade")

	var cluster model.Cluster

	clusterIDCompare := statecheck.CompareValue(compare.ValuesSame())

	// The same cluster as testAccClusterProvider113Dir, for the local build.
	vars := testAccAWSClusterVars(resourceName)

	withRF := func(rf int) config.Variables {
		v := maps.Clone(vars)
		v["replication_factor"] = config.IntegerVariable(rf)
		return v
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { acctest.PreCheck(t) },
		CheckDestroy: acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				// The configuration pins provider 1.13.
				ConfigDirectory: testAccClusterProvider113Dir,
				ConfigVariables: config.Variables{"name": config.StringVariable(resourceName)},
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("id"),
					),
				},
			},
			{
				ProtoV5ProviderFactories: protoV5ProviderFactories,
				ConfigDirectory:          testAccClusterDir,
				ConfigVariables:          vars,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("id"),
					),
					// The refresh writes the value that 1.13 always sent.
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("replication_factor"),
						knownvalue.Int64Exact(3),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
					testAccCheckClusterReplicationFactor(&cluster, 3),
				),
			},
			{
				// Writing down the real value is not a change.
				ProtoV5ProviderFactories: protoV5ProviderFactories,
				ConfigDirectory:          testAccClusterDir,
				ConfigVariables:          withRF(3),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("id"),
					),
				},
			},
			{
				// The replication factor is create-time only. PlanOnly keeps
				// this check from costing a second real cluster. An RF of 1
				// keeps min_nodes = 3 valid, so the plan reaches the
				// replacement.
				ProtoV5ProviderFactories: protoV5ProviderFactories,
				ConfigDirectory:          testAccClusterDir,
				ConfigVariables:          withRF(1),
				PlanOnly:                 true,
				ExpectNonEmptyPlan:       true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(
							"scylladbcloud_cluster.test",
							plancheck.ResourceActionDestroyBeforeCreate,
						),
					},
				},
			},
		},
	})
}
