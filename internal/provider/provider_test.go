package provider

import (
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-go/tfprotov5"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

var protoV5ProviderFactories map[string]func() (tfprotov5.ProviderServer, error) = protoV5ProviderFactoriesInit(context.Background())

func protoV5ProviderFactoriesInit(ctx context.Context) map[string]func() (tfprotov5.ProviderServer, error) {
	return map[string]func() (tfprotov5.ProviderServer, error){
		"scylladbcloud": func() (tfprotov5.ProviderServer, error) {
			providerServerFactory, _, err := ProtoV5ProviderServerFactory(ctx)
			if err != nil {
				return nil, err
			}
			return providerServerFactory(), nil
		},
	}
}

// The configurations of the acceptance tests are in testdata. testAccClusterDir
// is the cluster that most tests use. Its variables come from
// testAccAWSClusterVars or testAccGCPClusterVars.
var (
	testAccClusterDir            = config.StaticDirectory("testdata/cluster")
	testAccClusterXCloudDir      = config.StaticDirectory("testdata/cluster_xcloud")
	testAccClusterProvider112Dir = config.StaticDirectory("testdata/cluster_provider_1_12")
	testAccClusterProvider113Dir = config.StaticDirectory("testdata/cluster_provider_1_13")
	testAccClusterProvider19Dir  = config.StaticDirectory("testdata/cluster_provider_1_9")
	testAccVPCPeeringAcceptedDir = config.StaticDirectory("testdata/vpc_peering_accepted")
)

// testAccScyllaVersion is the Scylla version of the test clusters that set
// one. The test environment must offer it for new clusters.
const testAccScyllaVersion = "2026.1.1"

// testAccClusterNameVars returns the variables that each cluster
// configuration in testdata needs: the name, and a CIDR block that no other
// test cluster uses.
func testAccClusterNameVars(name string) config.Variables {
	return config.Variables{
		"name":       config.StringVariable(name),
		"cidr_block": config.StringVariable(acctest.ClusterCIDR(name)),
	}
}

// testAccAWSClusterVars returns the variables of testAccClusterDir for the
// usual AWS cluster: 3 i4i.large nodes, no backups and no encryption at rest.
// A test changes a copy to set other values.
func testAccAWSClusterVars(name string) config.Variables {
	v := testAccClusterNameVars(name)
	maps.Copy(v, config.Variables{
		"cloud":                 config.StringVariable("AWS"),
		"region":                config.StringVariable("us-east-1"),
		"node_type":             config.StringVariable("i4i.large"),
		"min_nodes":             config.IntegerVariable(3),
		"backup_retention_days": config.IntegerVariable(0),
		"encryption_at_rest":    testAccEncryptionEnabled(false),
	})
	return v
}

// testAccGCPClusterVars is testAccAWSClusterVars for GCP.
func testAccGCPClusterVars(name string) config.Variables {
	v := testAccAWSClusterVars(name)
	v["cloud"] = config.StringVariable("GCP")
	v["region"] = config.StringVariable("us-central1")
	v["node_type"] = config.StringVariable("n2d-highmem-2")
	return v
}

// testAccEncryptionEnabled is an encryption_at_rest block with only enabled.
func testAccEncryptionEnabled(enabled bool) config.Variable {
	return config.ObjectVariable(map[string]config.Variable{"enabled": config.BoolVariable(enabled)})
}

// testAccEncryptionKey is an encryption_at_rest block with only key_id, so
// that the test also covers the default of enabled.
func testAccEncryptionKey(keyID string) config.Variable {
	return config.ObjectVariable(map[string]config.Variable{"key_id": config.StringVariable(keyID)})
}

// testAccPeerVar is the peer variable of testdata/cluster/companions.tf.
func testAccPeerVar(vpcID, accountID, cidr string) config.Variable {
	return config.ObjectVariable(map[string]config.Variable{
		"vpc_id":     config.StringVariable(vpcID),
		"account_id": config.StringVariable(accountID),
		"cidr":       config.StringVariable(cidr),
	})
}

// testAccTGWVar is the tgw variable of testdata/cluster/companions.tf.
func testAccTGWVar(tgwID, ramARN, cidr string) config.Variable {
	return config.ObjectVariable(map[string]config.Variable{
		"id":      config.StringVariable(tgwID),
		"ram_arn": config.StringVariable(ramARN),
		"cidr":    config.StringVariable(cidr),
	})
}

// TestAccScyllaDBCloudCluster_basicAWS is in the smoke set, so it checks as
// much as it can on its one cluster: an allowlist rule, the cql_auth,
// cluster, clusters, vpc_peerings and cluster_connections data sources, and
// the import of the cluster and the rule. The framework checks that the plan
// after the apply is empty. With the variables of acctest.AWSPeerVPC set, it
// also creates, lists and imports a VPC peering. With the variables of
// acctest.AWSTransitGateway set, it also creates, lists and imports a
// cluster connection. The last step removes these resources and checks in
// the API that they are gone, while the cluster stays.
func TestAccScyllaDBCloudCluster_basicAWS(t *testing.T) {
	resourceName := acctest.RandomName("basic-aws")
	vars := testAccAWSClusterVars(resourceName)
	vars["scylla_version"] = config.StringVariable(testAccScyllaVersion)
	vars["availability_zone_ids"] = config.SetVariable(
		config.StringVariable("use1-az2"),
		config.StringVariable("use1-az4"),
		config.StringVariable("use1-az6"),
	)
	vars["allowlist_cidr"] = config.StringVariable("192.0.2.0/24")
	vars["read_cql_auth"] = config.BoolVariable(true)
	vars["read_cluster_data"] = config.BoolVariable(true)
	vars["read_network_data"] = config.BoolVariable(true)

	const (
		ruleAddr     = "scylladbcloud_allowlist_rule.test[0]"
		peerAddr     = "scylladbcloud_vpc_peering.test[0]"
		connAddr     = "scylladbcloud_cluster_connection.test[0]"
		clusterData  = "data.scylladbcloud_cluster.by_name[0]"
		clustersData = "data.scylladbcloud_clusters.test[0]"
		peersData    = "data.scylladbcloud_vpc_peerings.test[0]"
		connsData    = "data.scylladbcloud_cluster_connections.test[0]"
	)
	var (
		cluster                              model.Cluster
		clusterID, ruleID, peeringID, connID int64
		peers, conns                         int

		networkChecks []statecheck.StateCheck
		networkSteps  []resource.TestStep
		storeIDs      = []resource.TestCheckFunc{
			testAccStoreID("scylladbcloud_cluster.test", "cluster_id", &clusterID),
			testAccStoreID(ruleAddr, "rule_id", &ruleID),
		}
		deletedChecks = []resource.TestCheckFunc{
			acctest.CheckAllowlistRuleDeleted(t, &clusterID, &ruleID),
		}
	)
	if vpcID, accountID, cidr, ok := acctest.AWSPeerVPC(); ok {
		acctest.RequireOutsideClusterCIDRs(t, "TEST_SCYLLADB_CLOUD_PEER_CIDR", cidr)
		vars["peer"] = testAccPeerVar(vpcID, accountID, cidr)
		networkChecks = append(networkChecks,
			statecheck.ExpectKnownValue(
				peerAddr,
				tfjsonpath.New("peer_vpc_id"),
				knownvalue.StringExact(vpcID),
			),
			statecheck.ExpectKnownValue(
				peerAddr,
				tfjsonpath.New("connection_id"),
				knownvalue.StringRegexp(regexp.MustCompile(`^pcx-`)),
			),
			statecheck.CompareValuePairs(
				peerAddr, tfjsonpath.New("cluster_id"),
				"scylladbcloud_cluster.test", tfjsonpath.New("cluster_id"),
				compare.ValuesSame(),
			),
		)
		peers = 1
		for _, attr := range []string{
			"vpc_peering_id", "connection_id", "datacenter", "peer_vpc_id",
			"peer_account_id", "peer_region", "peer_cidr_blocks", "allow_cql",
		} {
			networkChecks = append(networkChecks, statecheck.CompareValuePairs(
				peersData, tfjsonpath.New("vpc_peerings").AtSliceIndex(0).AtMapKey(attr),
				peerAddr, tfjsonpath.New(attr),
				compare.ValuesSame(),
			))
		}
		networkSteps = append(networkSteps, testAccImportStep(testAccClusterDir, vars, peerAddr))
		storeIDs = append(storeIDs, testAccStoreID(peerAddr, "vpc_peering_id", &peeringID))
		deletedChecks = append(deletedChecks, acctest.CheckVPCPeeringDeleted(t, &clusterID, &peeringID))
	}
	if tgwID, ramARN, cidr, ok := acctest.AWSTransitGateway(); ok {
		acctest.RequireOutsideClusterCIDRs(t, "TEST_SCYLLADB_CLOUD_TGW_CIDR", cidr)
		vars["tgw"] = testAccTGWVar(tgwID, ramARN, cidr)
		networkChecks = append(networkChecks,
			statecheck.ExpectKnownValue(
				connAddr,
				tfjsonpath.New("status"),
				knownvalue.StringExact("ACTIVE"),
			),
			statecheck.ExpectKnownValue(
				connAddr,
				tfjsonpath.New("external_id"),
				knownvalue.StringRegexp(regexp.MustCompile(`^tgw-attach-`)),
			),
			statecheck.CompareValuePairs(
				connAddr, tfjsonpath.New("cluster_id"),
				"scylladbcloud_cluster.test", tfjsonpath.New("cluster_id"),
				compare.ValuesSame(),
			),
		)
		conns = 1
		for _, attr := range []string{
			"id", "name", "datacenter", "type", "status", "external_id", "cidrlist", "data",
		} {
			networkChecks = append(networkChecks, statecheck.CompareValuePairs(
				connsData, tfjsonpath.New("connections").AtSliceIndex(0).AtMapKey(attr),
				connAddr, tfjsonpath.New(attr),
				compare.ValuesSame(),
			))
		}
		networkSteps = append(networkSteps, testAccImportStep(testAccClusterDir, vars, connAddr))
		storeIDs = append(storeIDs, testAccStoreID(connAddr, "id", &connID))
		deletedChecks = append(deletedChecks, acctest.CheckConnectionDeleted(t, &clusterID, &connID))
	}
	networkChecks = append(networkChecks,
		statecheck.ExpectKnownValue(peersData, tfjsonpath.New("vpc_peerings"), knownvalue.ListSizeExact(peers)),
		statecheck.ExpectKnownValue(connsData, tfjsonpath.New("connections"), knownvalue.ListSizeExact(conns)),
	)

	// Without the variables of the optional resources, the configuration
	// has only the cluster.
	clusterOnly := maps.Clone(vars)
	for _, k := range []string{"allowlist_cidr", "read_cql_auth", "read_cluster_data", "read_network_data", "peer", "tgw"} {
		delete(clusterOnly, k)
	}
	badTGW := maps.Clone(clusterOnly)
	badTGW["tgw"] = testAccTGWVar("not-a-tgw-id", "", "10.251.0.0/24")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		TerraformVersionChecks:   testAccImportBlockVersion,
		Steps: slices.Concat([]resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: vars,
				ConfigStateChecks: append([]statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("availability_zone_ids"),
						knownvalue.SetExact([]knownvalue.Check{
							knownvalue.StringExact("use1-az2"),
							knownvalue.StringExact("use1-az4"),
							knownvalue.StringExact("use1-az6"),
						}),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("scylla_version"),
						knownvalue.StringExact(testAccScyllaVersion),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("ca_certificate"),
						knownvalue.StringRegexp(regexp.MustCompile(`^-----BEGIN CERTIFICATE-----`)),
					),
					// The configuration turns encryption at rest off.
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("enabled"),
						knownvalue.Bool(false),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("provider"),
						knownvalue.StringExact(""),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("key_id"),
						knownvalue.StringExact(""),
					),
					statecheck.CompareValuePairs(
						ruleAddr, tfjsonpath.New("cluster_id"),
						"scylladbcloud_cluster.test", tfjsonpath.New("cluster_id"),
						compare.ValuesSame(),
					),
					statecheck.ExpectKnownValue(
						ruleAddr,
						tfjsonpath.New("cidr_block"),
						knownvalue.StringExact("192.0.2.0/24"),
					),
					statecheck.ExpectKnownValue(
						ruleAddr,
						tfjsonpath.New("rule_id"),
						knownvalue.NotNull(),
					),
					statecheck.ExpectKnownValue(
						"data.scylladbcloud_cql_auth.test[0]",
						tfjsonpath.New("username"),
						knownvalue.StringRegexp(regexp.MustCompile(`.`)),
					),
					statecheck.ExpectKnownValue(
						"data.scylladbcloud_cql_auth.test[0]",
						tfjsonpath.New("password"),
						knownvalue.StringRegexp(regexp.MustCompile(`.`)),
					),
					statecheck.ExpectKnownValue(
						"data.scylladbcloud_cql_auth.test[0]",
						tfjsonpath.New("seeds"),
						knownvalue.StringRegexp(regexp.MustCompile(`.`)),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("cluster_id"),
						"scylladbcloud_cluster.test", tfjsonpath.New("cluster_id"),
						compare.ValuesSame(),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("datacenters").AtSliceIndex(0).AtMapKey("name"),
						"scylladbcloud_cluster.test", tfjsonpath.New("datacenter"),
						compare.ValuesSame(),
					),
					statecheck.ExpectKnownValue(
						clusterData,
						tfjsonpath.New("datacenters").AtSliceIndex(0).AtMapKey("region"),
						knownvalue.StringExact("us-east-1"),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("datacenters").AtSliceIndex(0).AtMapKey("replication_factor"),
						"scylladbcloud_cluster.test", tfjsonpath.New("replication_factor"),
						compare.ValuesSame(),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("client_encryption_mode"),
						"scylladbcloud_cluster.test", tfjsonpath.New("client_encryption_mode"),
						compare.ValuesSame(),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("ca_certificate"),
						"scylladbcloud_cluster.test", tfjsonpath.New("ca_certificate"),
						compare.ValuesSame(),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("encryption_at_rest"),
						"scylladbcloud_cluster.test", tfjsonpath.New("encryption_at_rest"),
						compare.ValuesSame(),
					),
					statecheck.CompareValuePairs(
						clusterData, tfjsonpath.New("nodes").AtSliceIndex(0).AtMapKey("node_disk_size"),
						"scylladbcloud_cluster.test", tfjsonpath.New("node_disk_size"),
						compare.ValuesSame(),
					),
					statecheck.ExpectKnownValue(
						clusterData,
						tfjsonpath.New("nodes"),
						knownvalue.ListSizeExact(3),
					),
					statecheck.ExpectKnownValue(
						clusterData,
						tfjsonpath.New("nodes").AtSliceIndex(0).AtMapKey("node_type"),
						knownvalue.StringExact("i4i.large"),
					),
					statecheck.ExpectKnownValue(
						clustersData,
						tfjsonpath.New("clusters"),
						knownvalue.ListSizeExact(1),
					),
					statecheck.CompareValuePairs(
						clustersData, tfjsonpath.New("clusters").AtSliceIndex(0).AtMapKey("cluster_id"),
						"scylladbcloud_cluster.test", tfjsonpath.New("cluster_id"),
						compare.ValuesSame(),
					),
				}, networkChecks...),
				Check: resource.ComposeTestCheckFunc(append([]resource.TestCheckFunc{
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
					func(s *terraform.State) error {
						if cluster.ScyllaVersion == nil {
							return fmt.Errorf("cluster ScyllaVersion is nil")
						}
						if cluster.ScyllaVersion.Version != testAccScyllaVersion {
							return fmt.Errorf("expected scylla_version %q, got %q",
								testAccScyllaVersion, cluster.ScyllaVersion.Version)
						}
						return nil
					},
				}, storeIDs...)...),
			},
		},
			testAccClusterImportSteps(testAccClusterDir, vars),
			[]resource.TestStep{
				testAccImportStep(testAccClusterDir, vars, ruleAddr),
			},
			networkSteps,
			[]resource.TestStep{
				{
					ConfigDirectory: testAccClusterDir,
					ConfigVariables: clusterOnly,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionNoop),
						},
					},
					Check: resource.ComposeAggregateTestCheckFunc(deletedChecks...),
				},
				// The API refuses a transit gateway ID with a bad form
				// before it makes anything. The API sends only the error
				// code, and the user must see the message of the code.
				{
					ConfigDirectory: testAccClusterDir,
					ConfigVariables: badTGW,
					ExpectError:     regexp.MustCompile(`API error 080011: Property data.tgwID validation failed`),
				},
			},
		),
	})
}

// testAccImportBlockVersion skips a test that has an import {} block step
// on Terraform before 1.5, which does not support the block. It skips the
// whole test, so these tests need Terraform 1.5 or later.
var testAccImportBlockVersion = []tfversion.TerraformVersionCheck{
	tfversion.SkipBelow(tfversion.Version1_5_0),
}

// testAccClusterImportSteps imports scylladbcloud_cluster.test with the
// terraform import command and with an import {} block. The import may
// differ from the state only in backup_retention_days, which the API does
// not return, and alternator_write_isolation, which Read sets only for
// Alternator clusters. The test case must use testAccImportBlockVersion.
func testAccClusterImportSteps(dir config.TestStepConfigFunc, vars config.Variables) []resource.TestStep {
	const addr = "scylladbcloud_cluster.test"
	return []resource.TestStep{
		testAccImportStep(dir, vars, addr, "backup_retention_days", "alternator_write_isolation"),
		{
			ConfigDirectory:    dir,
			ConfigVariables:    vars,
			ResourceName:       addr,
			ImportState:        true,
			ImportStateKind:    resource.ImportBlockWithID,
			ExpectNonEmptyPlan: true,
			ImportPlanChecks: resource.ImportPlanChecks{
				PreApply: []plancheck.PlanCheck{
					testAccExpectOnlyChanged(addr, "backup_retention_days"),
				},
			},
		},
	}
}

// testAccImportStep imports the resource at addr with the terraform import
// command. The imported state must be the same as the state of the test,
// except for the attributes in ignore.
func testAccImportStep(dir config.TestStepConfigFunc, vars config.Variables, addr string, ignore ...string) resource.TestStep {
	return resource.TestStep{
		ConfigDirectory:         dir,
		ConfigVariables:         vars,
		ResourceName:            addr,
		ImportStateIdFunc:       testAccResourceID(testAccStateKey(addr)),
		ImportState:             true,
		ImportStateVerify:       true,
		ImportStateVerifyIgnore: ignore,
	}
}

// testAccStateKey returns the key of the resource at addr in a
// *terraform.State. The state keeps a resource with a count index at
// "name.0", not at "name[0]".
func testAccStateKey(addr string) string {
	return strings.NewReplacer("[", ".", "]", "").Replace(addr)
}

// testAccStoreID returns a check that stores the integer attribute attr of
// the resource at addr in id, for a check in a later step.
func testAccStoreID(addr, attr string, id *int64) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(testAccStateKey(addr), attr, func(v string) error {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("%s: %s is not an ID: %w", addr, attr, err)
		}
		*id = n
		return nil
	})
}

// testAccExpectOnlyChanged is a plan check. It fails if the plan for the
// resource at addr changes an attribute that is not in attrs.
func testAccExpectOnlyChanged(addr string, attrs ...string) plancheck.PlanCheck {
	return expectOnlyChanged{addr: addr, attrs: attrs}
}

type expectOnlyChanged struct {
	addr  string
	attrs []string
}

func (e expectOnlyChanged) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	for _, rc := range req.Plan.ResourceChanges {
		if rc.Address != e.addr || rc.Change == nil {
			continue
		}
		before, _ := rc.Change.Before.(map[string]any)
		after, _ := rc.Change.After.(map[string]any)
		var changed []string
		for _, values := range []map[string]any{before, after} {
			for k := range values {
				if slices.Contains(e.attrs, k) || slices.Contains(changed, k) {
					continue
				}
				if !reflect.DeepEqual(before[k], after[k]) {
					changed = append(changed, k)
				}
			}
		}
		if len(changed) > 0 {
			slices.Sort(changed)
			resp.Error = fmt.Errorf("%s: the plan changes %v", e.addr, changed)
		}
		return
	}
	resp.Error = fmt.Errorf("%s is not in the plan", e.addr)
}

// testAccResourceID returns the ID of the resource at key in the state.
func testAccResourceID(key string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[key]
		if !ok || rs.Primary == nil {
			return "", fmt.Errorf("resource %q not found in state", key)
		}
		return rs.Primary.ID, nil
	}
}

// TestAccScyllaDBCloudVPCPeering_awsPeerRegion peers a cluster with the VPC of
// acctest.AWSRegionPeerVPC, in a region where ScyllaDB Cloud does not deploy
// clusters. Nobody accepts the peering, which is enough to create, refresh,
// import and delete it.
func TestAccScyllaDBCloudVPCPeering_awsPeerRegion(t *testing.T) {
	acctest.SkipIfShort(t)
	vpcID, accountID, cidr, region, ok := acctest.AWSRegionPeerVPC()
	if !ok {
		t.Skip("the TEST_SCYLLADB_CLOUD_REGION_PEER_* variables are not set")
	}
	acctest.RequireOutsideClusterCIDRs(t, "TEST_SCYLLADB_CLOUD_REGION_PEER_CIDR", cidr)
	region = strings.ToLower(region)

	const addr = "scylladbcloud_vpc_peering.test[0]"
	vars := testAccAWSClusterVars(acctest.RandomName("peer-region"))
	vars["peer"] = testAccPeerVar(vpcID, accountID, cidr)
	vars["peer_region"] = config.StringVariable(region)
	upper := maps.Clone(vars)
	upper["peer_region"] = config.StringVariable(strings.ToUpper(region))

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			acctest.PreCheck(t)
			// A region with clusters has a region ID, so the create would not
			// depend on the region name.
			if acctest.Client(t).Meta.ProviderByName("AWS").RegionByName(region) != nil {
				t.Fatalf("%q is a ScyllaDB Cloud region, set TEST_SCYLLADB_CLOUD_REGION_PEER_REGION to an AWS region without clusters", region)
			}
		},
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: vars,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("peer_region"), knownvalue.StringExact(region)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("connection_id"), knownvalue.StringRegexp(regexp.MustCompile(`^pcx-`))),
				},
			},
			testAccImportStep(testAccClusterDir, vars, addr),
			{
				// The letter case of the region is not a change.
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: upper,
				PlanOnly:        true,
			},
		},
	})
}

// TestAccScyllaDBCloudVPCPeering_cidrInPlaceAWS peers a cluster with the VPC of
// acctest.AWSPeerVPC and accepts the peering with the AWS provider, which
// needs the credentials of the peer account. It splits the peer CIDR in two
// halves. It adds the second half and then removes the first one in place:
// the peering keeps its ID. The same halves in another order plan no change.
func TestAccScyllaDBCloudVPCPeering_cidrInPlaceAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	vpcID, accountID, cidr, ok := acctest.AWSPeerVPC()
	if !ok {
		t.Skip("the TEST_SCYLLADB_CLOUD_PEER_* variables are not set")
	}
	acctest.RequireOutsideClusterCIDRs(t, "TEST_SCYLLADB_CLOUD_PEER_CIDR", cidr)
	first, second := testAccHalves(t, cidr)

	const addr = "scylladbcloud_vpc_peering.test"
	name := acctest.RandomName("peer-cidr")
	vars := func(blocks ...string) config.Variables {
		v := testAccClusterNameVars(name)
		v["region"] = config.StringVariable("us-east-1")
		v["peer"] = config.ObjectVariable(map[string]config.Variable{
			"vpc_id":     config.StringVariable(vpcID),
			"account_id": config.StringVariable(accountID),
		})
		list := make([]config.Variable, len(blocks))
		for i, b := range blocks {
			list[i] = config.StringVariable(b)
		}
		v["peer_cidr_blocks"] = config.ListVariable(list...)
		return v
	}
	cidrs := func(blocks ...string) statecheck.StateCheck {
		checks := make([]knownvalue.Check, len(blocks))
		for i, b := range blocks {
			checks[i] = knownvalue.StringExact(b)
		}
		return statecheck.ExpectKnownValue(addr, tfjsonpath.New("peer_cidr_blocks"), knownvalue.ListExact(checks))
	}
	inPlace := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		testAccExpectOnlyChanged(addr, "peer_cidr_blocks"),
	}}

	var clusterID, peeringID int64
	sameID := statecheck.CompareValue(compare.ValuesSame())

	// The configuration has a provider block for AWS, so each step, not the
	// test case, gives the providers.
	steps := []resource.TestStep{
		{
			ConfigVariables:   vars(first),
			ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(addr, tfjsonpath.New("vpc_peering_id"))},
			Check: resource.ComposeTestCheckFunc(
				testAccStoreID("scylladbcloud_cluster.test", "cluster_id", &clusterID),
				testAccStoreID(addr, "vpc_peering_id", &peeringID),
				acctest.AwaitVPCPeeringActive(t, &clusterID, &peeringID),
			),
		},
		{
			ConfigVariables:  vars(first, second),
			ConfigPlanChecks: inPlace,
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(addr, tfjsonpath.New("vpc_peering_id")),
				cidrs(first, second),
			},
		},
		{
			ConfigVariables: vars(second, first),
			PlanOnly:        true,
		},
		{
			ConfigVariables:  vars(second),
			ConfigPlanChecks: inPlace,
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(addr, tfjsonpath.New("vpc_peering_id")),
				cidrs(second),
			},
		},
	}
	for i := range steps {
		steps[i].ConfigDirectory = testAccVPCPeeringAcceptedDir
		steps[i].ProtoV5ProviderFactories = protoV5ProviderFactories
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { acctest.PreCheck(t) },
		CheckDestroy: acctest.CheckClusterDestroyed(t),
		Steps:        steps,
	})
}

// testAccHalves returns the two halves of the CIDR block cidr.
func testAccHalves(t *testing.T, cidr string) (first, second string) {
	t.Helper()
	p := netip.MustParsePrefix(cidr).Masked()
	if p.Bits() >= 32 {
		t.Fatalf("cannot split %s in two halves", cidr)
	}
	a := p.Addr().As4()
	// The second half sets the first bit after the prefix.
	binary.BigEndian.PutUint32(a[:], binary.BigEndian.Uint32(a[:])|1<<(31-p.Bits()))
	return netip.PrefixFrom(p.Addr(), p.Bits()+1).String(), netip.PrefixFrom(netip.AddrFrom4(a), p.Bits()+1).String()
}

// TestAccScyllaDBCloudCluster_xcloudAWS also updates the scaling policies in
// place. No new value needs more capacity. The cluster also does not scale
// in: vcpu_policy.min is for the whole cluster, and the smallest 3-node i4i
// cluster with at least 7 vCPUs (3 i4i.xlarge, 12 vCPUs) is also the
// smallest with at least 8.
func TestAccScyllaDBCloudCluster_xcloudAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("xcloud-aws")
	vars := testAccClusterNameVars(resourceName)
	updated := maps.Clone(vars)
	maps.Copy(updated, config.Variables{
		"min_gb":             config.IntegerVariable(400),
		"target_utilization": config.FloatVariable(0.8),
		"vcpu_min":           config.IntegerVariable(7),
	})
	policyPath := tfjsonpath.New("scaling").AtSliceIndex(0)

	var cluster model.Cluster

	clusterIDCompare := statecheck.CompareValue(compare.ValuesSame())

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		TerraformVersionChecks:   testAccImportBlockVersion,
		Steps: slices.Concat([]resource.TestStep{
			{
				ConfigDirectory: testAccClusterXCloudDir,
				ConfigVariables: vars,
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("cluster_id"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("scaling"),
						knownvalue.ListExact([]knownvalue.Check{
							knownvalue.ObjectPartial(
								map[string]knownvalue.Check{
									"instance_families": knownvalue.ListExact(
										[]knownvalue.Check{knownvalue.StringExact("i4i")},
									),
								},
							),
						}),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("availability_zone_ids"),
						knownvalue.SetExact([]knownvalue.Check{
							knownvalue.StringExact("use1-az2"),
							knownvalue.StringExact("use1-az4"),
							knownvalue.StringExact("use1-az6"),
						}),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			// Read takes another path for a cluster with a scaling block.
		},
			testAccClusterImportSteps(testAccClusterXCloudDir, vars),
			[]resource.TestStep{
				{
					ConfigDirectory: testAccClusterXCloudDir,
					ConfigVariables: updated,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionUpdate),
							testAccExpectOnlyChanged("scylladbcloud_cluster.test", "scaling"),
						},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						clusterIDCompare.AddStateValue(
							"scylladbcloud_cluster.test",
							tfjsonpath.New("cluster_id"),
						),
						statecheck.ExpectKnownValue(
							"scylladbcloud_cluster.test",
							policyPath.AtMapKey("storage_policy").AtSliceIndex(0).AtMapKey("min_gb"),
							knownvalue.Int64Exact(400),
						),
						statecheck.ExpectKnownValue(
							"scylladbcloud_cluster.test",
							policyPath.AtMapKey("storage_policy").AtSliceIndex(0).AtMapKey("target_utilization"),
							knownvalue.Float64Exact(0.8),
						),
						statecheck.ExpectKnownValue(
							"scylladbcloud_cluster.test",
							policyPath.AtMapKey("vcpu_policy").AtSliceIndex(0).AtMapKey("min"),
							knownvalue.Int64Exact(7),
						),
					},
					Check: resource.ComposeTestCheckFunc(
						acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
						func(*terraform.State) error {
							if n := len(cluster.Datacenters); n != 1 {
								return fmt.Errorf("expected 1 datacenter, got %d", n)
							}
							s := cluster.Datacenters[0].Scaling
							if s == nil || s.Policies == nil || s.Policies.Storage == nil || s.Policies.VCPU == nil {
								return fmt.Errorf("the cluster has no storage or vCPU policy: %+v", s)
							}
							wantStorage := model.ScalingStoragePolicy{Min: 400, TargetUtilization: 0.8}
							wantVCPU := model.ScalingVCPUPolicy{Min: 7}
							if *s.Policies.Storage != wantStorage || *s.Policies.VCPU != wantVCPU {
								return fmt.Errorf("expected the policies %+v, %+v in the API, got %+v, %+v",
									wantStorage, wantVCPU, *s.Policies.Storage, *s.Policies.VCPU)
							}
							return nil
						},
					),
				},
			},
		),
	})
}

func TestAccScyllaDBCloudCluster_basicAWSSingleAZ(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("basic-aws-single-az")
	vars := testAccAWSClusterVars(resourceName)
	vars["availability_zone_ids"] = config.SetVariable(config.StringVariable("use1-az2"))

	var cluster model.Cluster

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
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("availability_zone_ids"),
						knownvalue.SetExact([]knownvalue.Check{
							knownvalue.StringExact("use1-az2"),
						}),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
		},
	})
}

// TestAccScyllaDBCloudCluster_updateAWS updates each in-place field of a
// Standard cluster in its own step: min_nodes, then name (also after a rename
// outside Terraform), then backup_retention_days.
// The API does not return backup_retention_days. The provider sends it only
// when it deletes the cluster, so the test checks it only in the state.
func TestAccScyllaDBCloudCluster_updateAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("update-aws")
	scaledOut := testAccAWSClusterVars(resourceName)
	scaledOut["min_nodes"] = config.IntegerVariable(6)

	var cluster model.Cluster

	clusterIDCompare := statecheck.CompareValue(compare.ValuesSame())

	retentionStep := func(days int) resource.TestStep {
		vars := maps.Clone(scaledOut)
		vars["backup_retention_days"] = config.IntegerVariable(days)
		return resource.TestStep{
			ConfigDirectory: testAccClusterDir,
			ConfigVariables: vars,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionUpdate),
					testAccExpectOnlyChanged("scylladbcloud_cluster.test", "backup_retention_days"),
				},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				clusterIDCompare.AddStateValue(
					"scylladbcloud_cluster.test",
					tfjsonpath.New("cluster_id"),
				),
				statecheck.ExpectKnownValue(
					"scylladbcloud_cluster.test",
					tfjsonpath.New("backup_retention_days"),
					knownvalue.Int32Exact(int32(days)),
				),
			},
		}
	}

	// renameStep renames the cluster to name in place. preConfig runs
	// before the plan.
	renamed := resourceName + "-renamed"
	renameStep := func(name string, preConfig func()) resource.TestStep {
		vars := maps.Clone(scaledOut)
		vars["name"] = config.StringVariable(name)
		return resource.TestStep{
			PreConfig:       preConfig,
			ConfigDirectory: testAccClusterDir,
			ConfigVariables: vars,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionUpdate),
					testAccExpectOnlyChanged("scylladbcloud_cluster.test", "name"),
				},
			},
			ConfigStateChecks: []statecheck.StateCheck{
				clusterIDCompare.AddStateValue(
					"scylladbcloud_cluster.test",
					tfjsonpath.New("cluster_id"),
				),
				statecheck.ExpectKnownValue(
					"scylladbcloud_cluster.test",
					tfjsonpath.New("name"),
					knownvalue.StringExact(name),
				),
			},
			Check: resource.ComposeTestCheckFunc(
				acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				func(*terraform.State) error {
					if cluster.ClusterName != name {
						return fmt.Errorf("expected the name %q in the API, got %q", name, cluster.ClusterName)
					}
					return nil
				},
			),
		}
	}
	// renameOutside renames the cluster back to resourceName outside
	// Terraform, as the ScyllaDB Cloud UI does.
	renameOutside := func() {
		client := acctest.Client(t)
		req, err := client.RenameCluster(t.Context(), cluster.ID, resourceName)
		require.NoError(t, err)
		require.NoError(t, client.AwaitClusterRequest(t.Context(), req.ID))
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: testAccAWSClusterVars(resourceName),
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("cluster_id"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: scaledOut,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("scylladbcloud_cluster.test", plancheck.ResourceActionUpdate),
						testAccExpectOnlyChanged("scylladbcloud_cluster.test", "min_nodes"),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("cluster_id"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(6),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(6),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
					func(*terraform.State) error {
						if n := len(model.NodesByStatus(cluster.Nodes, "ACTIVE")); n != 6 {
							return fmt.Errorf("expected 6 active nodes in the API, got %d", n)
						}
						return nil
					},
				),
			},
			renameStep(renamed, nil),
			// The refresh reads the name from the API, so the plan renames
			// the cluster again, and does not replace it.
			renameStep(renamed, renameOutside),
			renameStep(resourceName, nil),
			retentionStep(2),
			// Back to 0, so that the destroy does not keep backups.
			retentionStep(0),
		},
	})
}

func TestAccScyllaDBCloudCluster_scaleOutFromOutside(t *testing.T) {
	acctest.SkipIfShort(t)
	ctx := t.Context()
	resourceName := acctest.RandomName("basic-aws-scale-out-outside")

	var cluster model.Cluster

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		Steps: []resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: testAccAWSClusterVars(resourceName),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			{
				PreConfig: func() {
					client := acctest.Client(t)

					err := client.AwaitNoInProgressRequests(ctx, cluster.ID)
					require.NoError(t, err)

					req, err := client.ResizeCluster(ctx, cluster.ID, cluster.Datacenter.ID, cluster.Datacenter.InstanceID, 6)
					require.NoError(t, err)

					err = client.AwaitClusterRequest(ctx, req.ID)
					require.NoError(t, err)
				},
				RefreshState: true,
				RefreshPlanChecks: resource.RefreshPlanChecks{
					PostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
			},
		},
	})
}

// TestAccScyllaDBCloudCluster_basicGCP leaves encryption_at_rest out, so it
// also checks the default of a GCP cluster. The enable_ear_gcp feature flag
// must be on in the target environment.
func TestAccScyllaDBCloudCluster_basicGCP(t *testing.T) {
	resourceName := acctest.RandomName("basic-gcp")
	vars := testAccGCPClusterVars(resourceName)
	delete(vars, "encryption_at_rest")

	var cluster model.Cluster

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		TerraformVersionChecks:   testAccImportBlockVersion,
		Steps: append([]resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: vars,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("enabled"),
						knownvalue.Bool(true),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("provider"),
						knownvalue.StringExact("scylla-gcp"),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			// Read takes another path for a GCP cluster.
		}, testAccClusterImportSteps(testAccClusterDir, vars)...),
	})
}

func TestAccScyllaDBCloudCluster_basicGCPBYOA(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("basic-gcp-byoa")

	byoaID := acctest.GCPBYOAID()
	if byoaID == "" {
		t.Skip("TEST_SCYLLADB_CLOUD_GCP_BYOA_ID must be set for this test")
	}
	id, err := strconv.Atoi(byoaID)
	if err != nil {
		t.Fatalf("TEST_SCYLLADB_CLOUD_GCP_BYOA_ID must be a number: %v", err)
	}
	vars := testAccGCPClusterVars(resourceName)
	vars["byoa_id"] = config.IntegerVariable(id)

	var cluster model.Cluster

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
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
		},
	})
}

func TestAccScyllaDBCloudCluster_encryptionAtRestEnabled(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("ear-enabled")
	enabled := testAccAWSClusterVars(resourceName)
	enabled["encryption_at_rest"] = testAccEncryptionEnabled(true)
	disabled := testAccAWSClusterVars(resourceName)

	var cluster model.Cluster

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		CheckDestroy:             acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: enabled,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("enabled"),
						knownvalue.Bool(true),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("provider"),
						knownvalue.StringExact("scylla-aws"),
					),
					// The API returns a key ID even for ScyllaDB-managed keys.
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("key_id"),
						knownvalue.StringRegexp(regexp.MustCompile(`^key-`)),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			{
				// Encryption at rest is create-time only, so any change must
				// plan a replacement rather than an in-place update. PlanOnly
				// keeps this assertion from costing a second real cluster.
				ConfigDirectory:    testAccClusterDir,
				ConfigVariables:    disabled,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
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

// TestAccScyllaDBCloudCluster_encryptionAtRestCMK needs a customer-managed key
// created up front in the ScyllaDB Cloud portal; there is no public keys API.
func TestAccScyllaDBCloudCluster_encryptionAtRestCMK(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("ear-cmk")

	keyID := acctest.EARKeyID()
	if keyID == "" {
		t.Skip("TEST_SCYLLADB_CLOUD_EAR_KEY_ID must be set for this test")
	}
	vars := testAccAWSClusterVars(resourceName)
	vars["encryption_at_rest"] = testAccEncryptionKey(keyID)

	var cluster model.Cluster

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
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("enabled"),
						knownvalue.Bool(true),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("provider"),
						knownvalue.StringExact("aws"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("key_id"),
						knownvalue.StringExact(keyID),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
		},
	})
}

// TestAccScyllaDBCloudCluster_defaultsAWS checks the defaults of an AWS
// cluster on one cluster: the configuration sets neither
// backup_retention_days nor encryption_at_rest.
func TestAccScyllaDBCloudCluster_defaultsAWS(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("defaults-aws")
	vars := testAccAWSClusterVars(resourceName)
	delete(vars, "backup_retention_days")
	delete(vars, "encryption_at_rest")

	var cluster model.Cluster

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
						tfjsonpath.New("backup_retention_days"),
						knownvalue.Int32Exact(1),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("enabled"),
						knownvalue.Bool(true),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("provider"),
						knownvalue.StringExact("scylla-aws"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("key_id"),
						knownvalue.StringRegexp(regexp.MustCompile(`^key-`)),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			{
				// The block is Computed, so leaving it out of the configuration
				// must keep planning a no-op rather than a replacement.
				ConfigDirectory: testAccClusterDir,
				ConfigVariables: vars,
				PlanOnly:        true,
			},
		},
	})
}

// TestAccScyllaDBCloudCluster_encryptionAtRestNoDiffOnUpgrade verifies that
// making encryption-at-rest default is backward compatible.
//
// encryption_at_rest is ForceNew, so if an absent block ever diffed against an
// existing cluster, upgrading the provider would destroy and recreate every
// cluster under management. 1.12 has no encryption_at_rest attribute at all,
// which makes it the real upgrade path: state written before the attribute
// existed, read by a provider that now defaults it on.
//
// Note: comment out any dev_overrides for scylladb/scylladbcloud in
// ~/.terraformrc before running this. An override wins over the version pin
// below and would silently test the local build against itself.
func TestAccScyllaDBCloudCluster_encryptionAtRestNoDiffOnUpgrade(t *testing.T) {
	acctest.SkipIfShort(t)
	resourceName := acctest.RandomName("ear-no-diff-on-upgrade")

	var cluster model.Cluster

	clusterIDCompare := statecheck.CompareValue(compare.ValuesSame())

	// The same cluster as testAccClusterProvider112Dir, for the local build.
	vars := testAccAWSClusterVars(resourceName)
	delete(vars, "encryption_at_rest")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { acctest.PreCheck(t) },
		CheckDestroy: acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				// The configuration pins provider 1.12.
				ConfigDirectory: testAccClusterProvider112Dir,
				ConfigVariables: testAccClusterNameVars(resourceName),
				ConfigStateChecks: []statecheck.StateCheck{
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("id"),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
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
					// Same cluster, not a replacement.
					clusterIDCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("id"),
					),
					// The cluster predates the default and stays unencrypted.
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("encryption_at_rest").AtSliceIndex(0).AtMapKey("enabled"),
						knownvalue.Bool(false),
					),
				},
			},
		},
	})
}

func TestAccScyllaDBCloudCluster_migrationV1ToV2(t *testing.T) {
	resourceName := acctest.RandomName("basic-aws-migration-v1-to-v2")

	var cluster model.Cluster

	nodeCountCompare := statecheck.CompareValue(compare.ValuesSame())

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:     func() { acctest.PreCheck(t) },
		CheckDestroy: acctest.CheckClusterDestroyed(t),
		Steps: []resource.TestStep{
			{
				// The configuration pins provider 1.9, the last release with
				// the v1 schema.
				ConfigDirectory: testAccClusterProvider19Dir,
				ConfigVariables: testAccClusterNameVars(resourceName),
				ConfigStateChecks: []statecheck.StateCheck{
					nodeCountCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
						knownvalue.Int32Exact(3),
					),
				},
				Check: resource.ComposeTestCheckFunc(
					acctest.CheckClusterExists(t, "scylladbcloud_cluster.test", &cluster),
				),
			},
			{
				ProtoV5ProviderFactories: protoV5ProviderFactories,
				ConfigDirectory:          testAccClusterDir,
				ConfigVariables:          testAccAWSClusterVars(resourceName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectEmptyPlan(),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					nodeCountCompare.AddStateValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("node_count"),
					),
					statecheck.ExpectKnownValue(
						"scylladbcloud_cluster.test",
						tfjsonpath.New("min_nodes"),
						knownvalue.Int32Exact(3),
					),
				},
			},
		},
	})
}

func TestProviderTraceEnvDefault(t *testing.T) {
	t.Setenv("SCYLLADB_CLOUD_TRACE", "from-env")

	p := New(context.Background())

	require.Equal(t, "from-env", p.Schema["trace"].Default)
}

func TestProviderTraceValidation(t *testing.T) {
	p := New(context.Background())
	validate := p.Schema["trace"].ValidateDiagFunc

	require.Nil(t, validate("valid-trace", cty.Path{}))

	diags := validate("bad\r\ntrace", cty.Path{})
	require.Len(t, diags, 1)
	require.Equal(t, diag.Error, diags[0].Severity)
	require.Equal(t, "invalid trace value", diags[0].Summary)
}
