package provider

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/acctest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

var testAccNotificationEmailsDir = config.StaticDirectory("testdata/notification_emails")

// TestAccScyllaDBCloudNotificationEmails_basic changes the notification
// emails of the test account. The account has one list, so the test puts the
// list that the account had back when it ends. An account with no list of
// its own then has the addresses that the API returned in place of a list.
func TestAccScyllaDBCloudNotificationEmails_basic(t *testing.T) {
	acctest.SkipIfShort(t)
	const addr = "scylladbcloud_notification_emails.test"
	var (
		c     *scylla.Client
		first = []string{"tf-acc-a@example.com", "TF Acc <tf-acc-b@example.com>"}
		last  = []string{"tf-acc-c@example.com"}
	)
	vars := func(emails ...string) config.Variables {
		list := make([]config.Variable, len(emails))
		for i, e := range emails {
			list[i] = config.StringVariable(e)
		}
		return config.Variables{"emails": config.ListVariable(list...)}
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			acctest.PreCheck(t)
			c = acctest.Client(t)
			saved, err := c.GetNotificationEmails(context.Background())
			if err != nil {
				t.Fatalf("cannot read the notification emails of the test account: %v", err)
			}
			t.Cleanup(func() {
				if err := c.SetNotificationEmails(context.Background(), saved); err != nil {
					t.Errorf("cannot set the notification emails of the test account back to %v: %v", saved, err)
				}
			})
		},
		ProtoV5ProviderFactories: protoV5ProviderFactories,
		// The API cannot remove all addresses, so destroy keeps them.
		CheckDestroy: func(*terraform.State) error { return testAccCheckNotificationEmails(c, last) },
		Steps: []resource.TestStep{
			{
				ConfigDirectory: testAccNotificationEmailsDir,
				ConfigVariables: vars(first...),
				Check: func(*terraform.State) error {
					return testAccCheckNotificationEmails(c, first)
				},
			},
			{
				ConfigDirectory: testAccNotificationEmailsDir,
				ConfigVariables: vars(first[1], first[0]),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			testAccImportStep(testAccNotificationEmailsDir, vars(first...), addr),
			{
				ConfigDirectory: testAccNotificationEmailsDir,
				ConfigVariables: vars(last...),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: func(*terraform.State) error {
					return testAccCheckNotificationEmails(c, last)
				},
			},
		},
	})
}

// testAccCheckNotificationEmails checks that the API has the notification
// emails want, in any order.
func testAccCheckNotificationEmails(c *scylla.Client, want []string) error {
	got, err := c.GetNotificationEmails(context.Background())
	if err != nil {
		return fmt.Errorf("cannot read the notification emails: %w", err)
	}
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		return fmt.Errorf("the notification emails are %v, want %v", got, want)
	}
	return nil
}
