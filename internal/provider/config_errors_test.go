package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

// The tests in this file plan invalid configurations with the real Terraform
// binary and check the error that the user sees. They run without TF_ACC and
// create nothing. The fake API serves only the deployment metadata and the
// account ID, which the provider loads when it starts, and the routes of api.
// A plan that calls the API for anything else fails the test.

// clusterBody is a valid Standard cluster. A test case replaces or adds
// arguments in it.
const clusterBody = `
  name      = "invalid"
  region    = "us-east-1"
  node_type = "i4i.large"
  min_nodes = 3
`

// scalingBody is a valid X Cloud cluster.
const scalingBody = `
  name   = "invalid"
  region = "us-east-1"
`

type configCase struct {
	name string
	// config is everything after the provider block.
	config string
	// providerArgs replaces the default token argument of the provider block.
	providerArgs string
	// err is a part of the error output, as literal text. Empty means that
	// the plan must succeed.
	err string
	// xfail is the ticket that adds the missing check. The case runs with
	// xfail.Run: it must fail until the ticket is done.
	xfail string
	// api adds routes to the fake API.
	api func(s *scyllatest.Server)
}

func clusterConfig(body string) string {
	return fmt.Sprintf("resource \"scylladbcloud_cluster\" \"test\" {%s}\n", body)
}

func runConfigCases(t *testing.T, cases []configCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.ServeMeta()
			srv.Reply(http.MethodGet, "/account/default", map[string]int64{"accountId": scyllatest.AccountID})
			if tc.api != nil {
				tc.api(srv)
			}

			providerArgs := tc.providerArgs
			if providerArgs == "" {
				providerArgs = `token = "test"`
			}
			step := resource.TestStep{
				Config: fmt.Sprintf(`provider "scylladbcloud" {
  endpoint = %q
  %s
}

%s`, srv.URL, providerArgs, tc.config),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			}
			if tc.err != "" {
				step.ExpectError = regexp.MustCompile(regexp.QuoteMeta(tc.err))
			}

			testCase := resource.TestCase{
				ProtoV5ProviderFactories: protoV5ProviderFactories,
				Steps:                    []resource.TestStep{step},
			}
			if tc.xfail != "" {
				xfail.Run(t, tc.xfail, func(t *xfail.T) { resource.UnitTest(t, testCase) })
				return
			}
			resource.UnitTest(t, testCase)
		})
	}
}

func TestClusterConfigErrors(t *testing.T) {
	t.Parallel()
	runConfigCases(t, []configCase{
		// The valid configurations show that an error comes from the
		// invalid argument, not from the test setup. They also use the
		// boundary values that each check must accept.
		{name: "valid standard cluster", config: clusterConfig(clusterBody + `
  replication_factor    = 1
  backup_retention_days = 60
  encryption_at_rest {
    key_id = "key-deadbeef"
  }
`)},
		{name: "valid x cloud cluster", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = ["i4i"]
    storage_policy {
      min_gb             = 100
      target_utilization = 0.9
    }
  }
`)},
		{name: "valid standard cluster with disk, version and zones", api: serveZones, config: clusterConfig(clusterBody + `
  node_disk_size        = 468
  scylla_version        = "2025.2.0"
  replication_factor    = 1
  availability_zone_ids = ["use1-az1"]
`)},
		{name: "valid x cloud cluster with AWS instance types", config: clusterConfig(scalingBody + `
  scaling {
    instance_types = ["i4i.large", "i4i.xlarge"]
  }
`)},
		{name: "valid x cloud cluster with instance types", config: clusterConfig(scalingBody + `
  backup_retention_days = 0
  scaling {
    instance_types = ["i4i.large"]
  }
  encryption_at_rest {
    enabled = false
  }
`)},

		{name: "min_nodes below 3", config: clusterConfig(scalingBody + `
  node_type = "i4i.large"
  min_nodes = 2
`), err: `min_nodes must be at least 3, got 2`},
		{name: "replication_factor below 1", config: clusterConfig(clusterBody + `
  replication_factor = 0
`), err: `replication_factor must be at least 1, got 0`},
		{name: "min_nodes not a multiple of replication_factor", config: clusterConfig(scalingBody + `
  node_type          = "i4i.large"
  min_nodes          = 5
  replication_factor = 2
`), err: `min_nodes must be a multiple of replication_factor (2), got 5`},
		{name: "min_nodes not a multiple of the default replication_factor", config: clusterConfig(scalingBody + `
  node_type = "i4i.large"
  min_nodes = 4
`), err: `min_nodes must be a multiple of replication_factor (3), got 4`},
		{name: "more availability zones than replication_factor", config: clusterConfig(clusterBody + `
  replication_factor    = 1
  availability_zone_ids = ["use1-az1", "use1-az4"]
`), err: `availability_zone_ids must have at most replication_factor (1) zones, got 2`},
		{name: "backup_retention_days above 60", config: clusterConfig(clusterBody + `
  backup_retention_days = 61
`), err: `backup_retention_days must be between 0 and 60, got 61`},
		{name: "backup_retention_days below 0", config: clusterConfig(clusterBody + `
  backup_retention_days = -1
`), err: `backup_retention_days must be between 0 and 60, got -1`},

		{
			name: "no scaling, min_nodes and node_type", config: clusterConfig(scalingBody),
			err: `either configure the "scaling" block or set both "min_nodes" and "node_type"`,
		},
		{name: "no scaling and min_nodes", config: clusterConfig(scalingBody + `
  node_type = "i4i.large"
`), err: `"min_nodes" is required when the "scaling" block is not configured`},
		{name: "no scaling and node_type", config: clusterConfig(scalingBody + `
  min_nodes = 3
`), err: `"node_type" is required when the "scaling" block is not configured`},

		{name: "scaling with no selector", config: clusterConfig(scalingBody + `
  scaling {
    vcpu_policy {
      min = 4
    }
  }
`), err: `exactly one of "instance_families" or "instance_types" must be configured in the "scaling" block`},
		{name: "scaling with both selectors", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = ["i8g"]
    instance_types    = ["i8g.large"]
  }
`), err: `exactly one of "instance_families" or "instance_types" must be configured in the "scaling" block`},
		{name: "scaling with an empty instance_families", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = []
  }
`), err: `Attribute scaling.0.instance_families requires 1 item minimum`},
		{name: "scaling with an empty instance_types", config: clusterConfig(scalingBody + `
  scaling {
    instance_types = []
  }
`), err: `Attribute scaling.0.instance_types requires 1 item minimum`},
		{name: "scaling with min_nodes", config: clusterConfig(scalingBody + `
  min_nodes = 3
  scaling {
    instance_families = ["i8g"]
  }
`), err: `"min_nodes": conflicts with scaling`},
		{name: "scaling with node_type", config: clusterConfig(scalingBody + `
  node_type = "i4i.large"
  scaling {
    instance_families = ["i8g"]
  }
`), err: `"node_type": conflicts with scaling`},
		{name: "scaling with node_disk_size", config: clusterConfig(scalingBody + `
  node_disk_size = 500
  scaling {
    instance_families = ["i8g"]
  }
`), err: `"node_disk_size": conflicts with scaling`},
		{name: "target_utilization 0", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = ["i8g"]
    storage_policy {
      min_gb             = 100
      target_utilization = 0
    }
  }
`), err: `target_utilization must be between 0.7 and 0.9, got 0`},
		{name: "target_utilization below 0.7", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = ["i8g"]
    storage_policy {
      min_gb             = 100
      target_utilization = 0.5
    }
  }
`), err: `target_utilization must be between 0.7 and 0.9, got 0.5`},
		{name: "target_utilization above 0.9", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = ["i8g"]
    storage_policy {
      min_gb             = 100
      target_utilization = 0.95
    }
  }
`), err: `target_utilization must be between 0.7 and 0.9, got 0.95`},

		{name: "valid alternator cluster", config: clusterConfig(clusterBody + `
  user_api_interface         = "ALTERNATOR"
  alternator_write_isolation = "forbid"
`)},
		// The create does not send an empty user_api_interface.
		{name: "empty user_api_interface", config: clusterConfig(clusterBody + `
  user_api_interface = ""
`)},
		{name: "unknown user_api_interface", config: clusterConfig(clusterBody + `
  user_api_interface = "MONGODB"
`), err: `expected user_api_interface to be one of ["CQL" "ALTERNATOR"], got MONGODB`},
		{name: "user_api_interface in lower case", config: clusterConfig(clusterBody + `
  user_api_interface = "cql"
`), err: `expected user_api_interface to be one of ["CQL" "ALTERNATOR"], got cql`},
		{name: "unknown alternator_write_isolation", config: clusterConfig(clusterBody + `
  user_api_interface         = "ALTERNATOR"
  alternator_write_isolation = "sometimes"
`), err: `expected alternator_write_isolation to be one of ["forbid" "only_rmw_uses_lwt" "always"] for an ALTERNATOR cluster, got "sometimes"`},
		{name: "empty alternator_write_isolation", config: clusterConfig(clusterBody + `
  user_api_interface         = "ALTERNATOR"
  alternator_write_isolation = ""
`), err: `expected alternator_write_isolation to be one of ["forbid" "only_rmw_uses_lwt" "always"] for an ALTERNATOR cluster, got ""`},
		// The create of a CQL cluster does not send alternator_write_isolation.
		{name: "alternator_write_isolation of a CQL cluster", config: clusterConfig(clusterBody + `
  alternator_write_isolation = "sometimes"
`)},

		// The create does not send an empty cidr_block.
		{name: "empty cidr_block", config: clusterConfig(clusterBody + `
  cidr_block = ""
`)},
		{name: "cidr_block not a CIDR", config: clusterConfig(clusterBody + `
  cidr_block = "10.0.1.0"
`), err: `expected "cidr_block" to be a valid CIDR Value, got 10.0.1.0: invalid CIDR address: 10.0.1.0`},

		{name: "key_id with encryption off", config: clusterConfig(clusterBody + `
  encryption_at_rest {
    enabled = false
    key_id  = "key-deadbeef"
  }
`), err: `"key_id" cannot be set when "enabled" is false in the "encryption_at_rest" block`},
		{name: "key_id not a portal key ID", config: clusterConfig(clusterBody + `
  encryption_at_rest {
    key_id = "arn:aws:kms:us-east-1:123456789012:key/deadbeef"
  }
`), err: `invalid "key_id" "arn:aws:kms:us-east-1:123456789012:key/deadbeef" in the "encryption_at_rest" block`},
		{name: "encryption on an unsupported cloud", config: clusterConfig(clusterBody + `
  cloud = "AZURE"
  encryption_at_rest {
    enabled = true
  }
`), err: `encryption at rest is not supported for cloud "AZURE"`},
	})
}

// terraformData returns a terraform_data resource name with the HCL value
// input. The plan does not know its output, terraform_data.<name>.output.
func terraformData(name, input string) string {
	return fmt.Sprintf("resource \"terraform_data\" %q {\n  input = %s\n}\n", name, input)
}

// The plan checks the cloud data against the deployment metadata and the
// API. A value that the plan does not know is not checked.
func TestClusterCloudDataErrors(t *testing.T) {
	t.Parallel()
	runConfigCases(t, []configCase{
		{name: "unknown cloud", config: clusterConfig(clusterBody + `
  cloud = "ORACLE"
`), err: `unrecognized value "ORACLE" for "cloud" attribute`},
		{name: "unknown region", config: clusterConfig(`
  name      = "invalid"
  region    = "mars-north-1"
  node_type = "i4i.large"
  min_nodes = 3
`), err: `unrecognized value "mars-north-1" for "region" attribute`},
		{name: "unknown node_type", config: clusterConfig(`
  name      = "invalid"
  region    = "us-east-1"
  node_type = "x9.huge"
  min_nodes = 3
`), err: `unsupported node_type "x9.huge" in region us-east-1`},
		{name: "node_disk_size not of node_type", config: clusterConfig(clusterBody + `
  node_disk_size = 1
`), err: `unrecognized value combination: "i4i.large" for "node_type" and 1 for "node_disk_size" attributes`},
		// The create uses the default version.
		{name: "empty scylla_version", config: clusterConfig(clusterBody + `
  scylla_version = ""
`)},
		{name: "unknown scylla_version", config: clusterConfig(clusterBody + `
  scylla_version = "1.0.0"
`), err: `unrecognized value "1.0.0" for "scylla_version" attribute`},
		{name: "unknown scaling instance family", config: clusterConfig(scalingBody + `
  scaling {
    instance_families = ["z9"]
  }
`), err: `unsupported scaling instance_family "z9" in region us-east-1`},
		{name: "unknown scaling instance type", config: clusterConfig(scalingBody + `
  scaling {
    instance_types = ["i4i.large", "z9.large"]
  }
`), err: `unsupported scaling instance_type "z9.large" in region us-east-1`},
		{name: "unknown availability zone", api: serveZones, config: clusterConfig(clusterBody + `
  replication_factor    = 1
  availability_zone_ids = ["use1-az9"]
`), err: `invalid availability zone IDs [use1-az9]; available AZ IDs for this region are: [use1-az1 use1-az4]`},

		{name: "region unknown at plan", config: terraformData("region", `"mars-north-1"`) + clusterConfig(`
  name                  = "invalid"
  region                = terraform_data.region.output
  node_type             = "x9.huge"
  min_nodes             = 3
  replication_factor    = 1
  availability_zone_ids = ["use1-az9"]
`)},
		{name: "node_disk_size unknown at plan", config: terraformData("disk_size", "1") + clusterConfig(clusterBody+`
  node_disk_size = terraform_data.disk_size.output
`)},
		{name: "byoa_id unknown at plan", config: terraformData("byoa", "1000") + clusterConfig(clusterBody+`
  byoa_id               = terraform_data.byoa.output
  replication_factor    = 1
  availability_zone_ids = ["use1-az9"]
`)},
		{name: "known values are checked when others are unknown", config: terraformData("region", `"us-east-1"`) + clusterConfig(`
  name           = "invalid"
  region         = terraform_data.region.output
  node_type      = "i4i.large"
  min_nodes      = 3
  scylla_version = "1.0.0"
`), err: `unrecognized value "1.0.0" for "scylla_version" attribute`},
		{name: "node_type is checked when node_disk_size is unknown", config: terraformData("disk_size", "468") + clusterConfig(`
  name           = "invalid"
  region         = "us-east-1"
  node_type      = "x9.huge"
  node_disk_size = terraform_data.disk_size.output
  min_nodes      = 3
`), err: `unsupported node_type "x9.huge" in region us-east-1`},
	})
}

func TestProviderConfigErrors(t *testing.T) {
	t.Parallel()
	runConfigCases(t, []configCase{
		{name: "empty token", providerArgs: `token = ""`, config: clusterConfig(clusterBody), err: `token is required`},
		{name: "trace with a line break", providerArgs: `token = "test"
  trace = "a\nb"`, config: clusterConfig(clusterBody), err: `invalid trace value`},
	})
}

// The API stores an IP address as /32, so the create does not find a rule
// for an IP address without a prefix length.
func TestAllowlistRuleConfigErrors(t *testing.T) {
	t.Parallel()
	const rule = `resource "scylladbcloud_allowlist_rule" "test" {
  cluster_id = 1
  cidr_block = %q
}
`
	runConfigCases(t, []configCase{
		{name: "one IP address", config: fmt.Sprintf(rule, "10.0.1.5/32")},
		{
			name:   "IP address without a prefix length",
			config: fmt.Sprintf(rule, "10.0.1.5"),
			err:    `expected "cidr_block" to be a valid CIDR Value, got 10.0.1.5: invalid CIDR address: 10.0.1.5`,
		},
	})
}

func TestNotificationEmailsConfigErrors(t *testing.T) {
	t.Parallel()
	const emails = `resource "scylladbcloud_notification_emails" "test" {
  emails = [%q]
}
`
	runConfigCases(t, []configCase{
		// ScyllaDB Cloud accepts each address that net/mail parses.
		{name: "address with a name", config: fmt.Sprintf(emails, "Ops Team <ops@example.com>")},
		{
			name:   "address without a domain",
			config: fmt.Sprintf(emails, "ops"),
			err: `emails: "ops" is not a valid email address (mail: missing '@' or angle-addr). ` +
				`Use an address such as "ops@example.com" or "Ops <ops@example.com>"`,
		},
		{
			name:   "two addresses in one item",
			config: fmt.Sprintf(emails, "a@example.com, b@example.com"),
			err:    `emails: "a@example.com, b@example.com" is not a valid email address (mail: expected single address`,
		},
	})
}

func TestVPCPeeringConfigErrors(t *testing.T) {
	t.Parallel()
	const peering = `resource "scylladbcloud_vpc_peering" "test" {
  cluster_id       = 1
  datacenter       = "AWS_US_EAST_1"
  peer_vpc_id      = "vpc-1"
  peer_cidr_blocks = %s
  peer_region      = "us-east-1"
  peer_account_id  = "123456789012"
}
`
	runConfigCases(t, []configCase{
		// The API splits the list at commas.
		{name: "CIDR blocks joined with a comma", config: fmt.Sprintf(peering, `["10.1.0.0/16,10.2.0.0/16"]`)},
		{
			name:   "peer_cidr_blocks not a CIDR",
			config: fmt.Sprintf(peering, `["10.1.0.0/16", "10.2.0.0"]`),
			err:    `expected "peer_cidr_blocks" to be a CIDR block, got "10.2.0.0"`,
		},
		{
			name:   "part after a comma not a CIDR",
			config: fmt.Sprintf(peering, `["10.1.0.0/16, 10.2.0.0/16"]`),
			err:    `expected "peer_cidr_blocks" to be a CIDR block, got " 10.2.0.0/16"`,
		},
	})
}

func TestCQLAuthConfigErrors(t *testing.T) {
	t.Parallel()
	runConfigCases(t, []configCase{
		{name: "cluster_id 0", config: `data "scylladbcloud_cql_auth" "test" {
  cluster_id = 0
}
`, err: `cluster_id must be greater than 0`},
	})
}

func TestConnectionConfigErrors(t *testing.T) {
	t.Parallel()
	runConfigCases(t, []configCase{
		{name: "data key not lowercase", config: `resource "scylladbcloud_cluster_connection" "test" {
  cluster_id = 1
  datacenter = "AWS_US_EAST_1"
  cidrlist   = ["10.1.0.0/16"]
  type       = "AWS_TGW_ATTACHMENT"
  data = {
    tgwid = "tgw-1"
    RamArn = "arn:aws:ram:us-east-1:123456789012:resource-share/1"
  }
}
`, err: `data keys must be lowercase: RamArn`},
		{name: "type AWS_PRIVATE_LINK", config: `resource "scylladbcloud_cluster_connection" "test" {
  cluster_id = 1
  datacenter = "AWS_US_EAST_1"
  cidrlist   = ["10.1.0.0/16"]
  type       = "AWS_PRIVATE_LINK"
  data = {
    tgwid = "tgw-1"
  }
}
`, err: `type "AWS_PRIVATE_LINK" is not supported by scylladbcloud_cluster_connection, expected one of: AWS_TGW_ATTACHMENT, AWS_VPC_PEERING, GCP_VPC_PEERING`},
		{name: "type GCP_PRIVATE_SERVICE_CONNECT", config: `resource "scylladbcloud_cluster_connection" "test" {
  cluster_id = 1
  datacenter = "GCP_US_EAST1"
  cidrlist   = ["10.1.0.0/16"]
  type       = "GCP_PRIVATE_SERVICE_CONNECT"
  data = {
    tgwid = "tgw-1"
  }
}
`, err: `type "GCP_PRIVATE_SERVICE_CONNECT" is not supported by scylladbcloud_cluster_connection, expected one of: AWS_TGW_ATTACHMENT, AWS_VPC_PEERING, GCP_VPC_PEERING`},
		{name: "unknown type", config: `resource "scylladbcloud_cluster_connection" "test" {
  cluster_id = 1
  datacenter = "AWS_US_EAST_1"
  cidrlist   = ["10.1.0.0/16"]
  type       = "AWS_CARRIER_PIGEON"
  data = {
    tgwid = "tgw-1"
  }
}
`, err: `unknown type "AWS_CARRIER_PIGEON", expected one of: AWS_TGW_ATTACHMENT, AWS_VPC_PEERING, GCP_VPC_PEERING`},
	})
}

// The plan reads the datacenters of the cluster to check the connection
// datacenter.
func TestConnectionDatacenterErrors(t *testing.T) {
	t.Parallel()
	const connection = `resource "scylladbcloud_cluster_connection" "test" {
  cluster_id = %s
  datacenter = %q
  cidrlist   = ["10.1.0.0/16"]
  type       = "AWS_TGW_ATTACHMENT"
  data = {
    tgwid = "tgw-1"
  }
}
`
	runConfigCases(t, []configCase{
		{
			name: "valid datacenter", api: serveDatacenters,
			config: fmt.Sprintf(connection, "1", "aws_us_east_1"),
		},
		{
			name: "unknown datacenter", api: serveDatacenters,
			config: fmt.Sprintf(connection, "1", "MARS_NORTH_1"),
			err:    `unknown datacenter "MARS_NORTH_1" for cluster 1, expected one of: AWS_US_EAST_1`,
		},
		{
			name:   "cluster_id unknown at plan",
			config: terraformData("cluster", "1") + fmt.Sprintf(connection, "terraform_data.cluster.output", "MARS_NORTH_1"),
		},
	})
}

// serveZones answers the AWS cloud account 7 of ScyllaDB and its zones
// use1-az1 and use1-az4.
func serveZones(s *scyllatest.Server) {
	s.Reply(http.MethodGet, fmt.Sprintf("/account/%d/cloud-account", scyllatest.AccountID), []model.CloudAccount{
		{ID: 7, CloudProviderID: scyllatest.AWSProviderID, Owner: "Scylla", State: "ACTIVE"},
	})
	s.ServeZones(7, "use1-az1", "use1-az4")
}

// serveDatacenters answers the datacenters of cluster 1: AWS_US_EAST_1.
func serveDatacenters(s *scyllatest.Server) { s.ServeDatacenters(1) }
