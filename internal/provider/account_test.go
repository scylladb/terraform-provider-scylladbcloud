package provider

import (
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
)

// TestAccScyllaDBCloudAccountDataSource reads the account of the test token
// from the real API. It must be the account that the provider uses for all
// requests. The test creates nothing, so it also runs with -short.
func TestAccScyllaDBCloudAccountDataSource(t *testing.T) {
	const address = "data.scylladbcloud_account.current"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `data "scylladbcloud_account" "current" {}`,
			Check: func(s *terraform.State) error {
				id := strconv.FormatInt(acctest.Client(t).AccountID, 10)
				return resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", id),
					resource.TestCheckResourceAttr(address, "account_id", id),
				)(s)
			},
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(address, tfjsonpath.New("name"), knownvalue.StringRegexp(regexp.MustCompile(`.`))),
				statecheck.ExpectKnownValue(address, tfjsonpath.New("status"), knownvalue.StringExact("ACTIVE")),
				// The tests create clusters, so the token cannot be a viewer.
				statecheck.ExpectKnownValue(address, tfjsonpath.New("role"), knownvalue.StringRegexp(regexp.MustCompile(`^(ADMIN|MAINTAINER)$`))),
			},
		}},
	})
}
