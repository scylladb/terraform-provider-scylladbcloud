package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
)

// TestAccScyllaDBCloudCluster_planRefusesInvalidValues plans invalid values
// against the deployment metadata and the zones of the real API. The plan
// fails, so the test creates nothing. It is fast, so it also runs with
// -short.
func TestAccScyllaDBCloudCluster_planRefusesInvalidValues(t *testing.T) {
	name := acctest.RandomName("plan-refuse")
	with := func(key string, value config.Variable) config.Variables {
		v := testAccAWSClusterVars(name)
		v[key] = value
		return v
	}
	zones := with("replication_factor", config.IntegerVariable(1))
	zones["availability_zone_ids"] = config.SetVariable(config.StringVariable("use1-az99"))

	steps := []resource.TestStep{
		{
			ConfigVariables: with("region", config.StringVariable("mars-north-1")),
			ExpectError:     regexp.MustCompile(`unrecognized value "mars-north-1" for "region" attribute`),
		},
		{
			ConfigVariables: with("node_type", config.StringVariable("x9.huge")),
			ExpectError:     regexp.MustCompile(`unsupported node_type "x9.huge" in region us-east-1`),
		},
		{
			ConfigVariables: with("scylla_version", config.StringVariable("1.0.0")),
			ExpectError:     regexp.MustCompile(`unrecognized value "1.0.0" for "scylla_version" attribute`),
		},
		{
			ConfigVariables: zones,
			ExpectError:     regexp.MustCompile(`invalid availability zone IDs \[use1-az99\]`),
		},
		{
			// The API stores an IP address as /32, so the create does not
			// find a rule for an IP address without a prefix length.
			ConfigVariables: with("allowlist_cidr", config.StringVariable("192.0.2.1")),
			ExpectError:     regexp.MustCompile(`expected "cidr_block" to be a valid CIDR Value`),
		},
		{
			// The API cannot turn encryption off.
			ConfigVariables: with("client_encryption_mode", config.StringVariable("disabled")),
			ExpectError:     regexp.MustCompile(`expected client_encryption_mode to be one of \["required" "optional"\], got disabled`),
		},
	}
	for i := range steps {
		steps[i].ConfigDirectory = testAccClusterDir
		steps[i].PlanOnly = true
	}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		Steps:                    steps,
	})
}
