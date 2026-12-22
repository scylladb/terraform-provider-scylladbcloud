package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
)

// TestAccScyllaDBCloudDeploymentDataSources reads the deployment data
// sources from the real API. They must list the region, the node type and
// the ScyllaDB version that the cluster tests deploy, and a vector search
// node type: on AWS the type that the vector search test creates, on GCP
// a type that the lab offers. The test creates nothing, so it also runs
// with -short.
func TestAccScyllaDBCloudDeploymentDataSources(t *testing.T) {
	for _, tt := range []struct{ cloud, region, nodeType, vectorSearchNodeType string }{
		{cloud: "AWS", region: "us-east-1", nodeType: "i4i.large", vectorSearchNodeType: "t4g.medium"},
		{cloud: "GCP", region: "us-central1", nodeType: "n2d-highmem-2", vectorSearchNodeType: "n4-highmem-2"},
	} {
		t.Run(tt.cloud, func(t *testing.T) {
			outputTrue := func(name string) statecheck.StateCheck {
				return statecheck.ExpectKnownOutputValue(name, knownvalue.Bool(true))
			}
			resource.ParallelTest(t, resource.TestCase{
				PreCheck:                 func() { acctest.PreCheck(t) },
				ProtoV5ProviderFactories: protoV5ProviderFactories,
				Steps: []resource.TestStep{{
					ConfigDirectory: config.StaticDirectory("testdata/deployment"),
					ConfigVariables: config.Variables{
						"cloud":                   config.StringVariable(tt.cloud),
						"region":                  config.StringVariable(tt.region),
						"node_type":               config.StringVariable(tt.nodeType),
						"vector_search_node_type": config.StringVariable(tt.vectorSearchNodeType),
						"scylla_version":          config.StringVariable(testAccScyllaVersion),
					},
					ConfigStateChecks: []statecheck.StateCheck{
						outputTrue("has_region"),
						outputTrue("has_node_type"),
						outputTrue("has_vector_search_node_type"),
						outputTrue("has_scylla_version"),
						outputTrue("has_default_version"),
						// A cluster with replication factor 3 puts its racks
						// in 3 zones.
						statecheck.ExpectKnownOutputValue("zone_count", knownvalue.Int64Func(func(n int64) error {
							if n < 3 {
								return fmt.Errorf("got %d zones, want at least 3", n)
							}
							return nil
						})),
					},
				}},
			})
		})
	}
}

// TestAccScyllaDBCloudAvailabilityZones_nodeType filters the zones by a node
// type that AWS offers in only some zones of us-east-1. All node types of the
// GCP lab region are in each of its zones, so the test uses only AWS. It
// creates nothing, so it also runs with -short.
func TestAccScyllaDBCloudAvailabilityZones_nodeType(t *testing.T) {
	var checks []statecheck.StateCheck
	for _, output := range []string{"has_zones", "has_fewer_zones", "zones_in_region"} {
		checks = append(checks, statecheck.ExpectKnownOutputValue(output, knownvalue.Bool(true)))
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		Steps: []resource.TestStep{{
			ConfigDirectory:   config.StaticDirectory("testdata/availability_zones"),
			ConfigStateChecks: checks,
		}},
	})
}
