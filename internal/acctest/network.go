package acctest

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// AWSTransitGateway returns the AWS transit gateway for the cluster
// connection tests, and false when one of its variables is not set. The
// gateway is in us-east-1 and the RAM share in ramARN shares it with the
// ScyllaDB Cloud account. cidr is the network behind the gateway. It must
// not overlap ClusterCIDRs.
func AWSTransitGateway() (tgwID, ramARN, cidr string, ok bool) {
	tgwID = os.Getenv("TEST_SCYLLADB_CLOUD_TGW_ID")
	ramARN = os.Getenv("TEST_SCYLLADB_CLOUD_TGW_RAM_ARN")
	cidr = os.Getenv("TEST_SCYLLADB_CLOUD_TGW_CIDR")
	return tgwID, ramARN, cidr, tgwID != "" && ramARN != "" && cidr != ""
}

// RequireOutsideClusterCIDRs fails the test when the CIDR in the variable
// env is not valid or overlaps ClusterCIDRs. A network that the test
// clusters connect to must not overlap them.
func RequireOutsideClusterCIDRs(t testing.TB, env, cidr string) {
	t.Helper()
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		t.Fatalf("%s: %v", env, err)
	}
	if p.Overlaps(netip.MustParsePrefix(ClusterCIDRs)) {
		t.Fatalf("%s %s overlaps %s, the CIDR range of the test clusters", env, cidr, ClusterCIDRs)
	}
}

// CheckAllowlistRuleDeleted returns a check that fails while the API lists
// the allowlist rule *ruleID of the cluster *clusterID. An earlier step
// sets the IDs. The API removes a rule from the list before the delete
// call returns, so the check reads the list one time.
func CheckAllowlistRuleDeleted(t testing.TB, clusterID, ruleID *int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := sharedClient()
		if err != nil {
			return err
		}
		rules, err := c.ListAllowlistRules(t.Context(), *clusterID)
		if err != nil {
			return fmt.Errorf("cannot confirm that allowlist rule %d is deleted: %w", *ruleID, err)
		}
		for _, r := range rules {
			if r.ID == *ruleID {
				return fmt.Errorf("allowlist rule %d of cluster %d still exists", *ruleID, *clusterID)
			}
		}
		return nil
	}
}

// CheckVPCPeeringDeleted returns a check that fails unless the API confirms
// that the VPC peering *peeringID of the cluster *clusterID is deleted. An
// earlier step sets the IDs.
func CheckVPCPeeringDeleted(t testing.TB, clusterID, peeringID *int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := sharedClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(t.Context(), deleteWaitTimeout)
		defer cancel()
		if err := awaitVPCPeeringDeleted(ctx, c, *clusterID, *peeringID); err != nil {
			return fmt.Errorf("cannot confirm that VPC peering %d of cluster %d is deleted: %w", *peeringID, *clusterID, err)
		}
		return nil
	}
}

// AwaitVPCPeeringActive returns a check that waits until the API shows the
// VPC peering *peeringID of the cluster *clusterID as ACTIVE. An earlier
// check sets the IDs. The API sees an acceptance of the peer account only
// some time after it.
func AwaitVPCPeeringActive(t testing.TB, clusterID, peeringID *int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := sharedClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(t.Context(), activeWaitTimeout)
		defer cancel()
		tick := time.NewTicker(c.PollInterval)
		defer tick.Stop()
		for {
			p, err := c.GetClusterVPCPeering(ctx, *clusterID, *peeringID)
			if err != nil {
				return fmt.Errorf("cannot read VPC peering %d of cluster %d: %w", *peeringID, *clusterID, err)
			}
			switch p.Status {
			case "ACTIVE":
				return nil
			case "INITIATING_REQUEST", "PENDING_ACCEPTANCE", "PROVISIONING":
			default:
				return fmt.Errorf("VPC peering %d of cluster %d is %s, so it cannot become ACTIVE", *peeringID, *clusterID, p.Status)
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				return fmt.Errorf("VPC peering %d of cluster %d is still %s: %w", *peeringID, *clusterID, p.Status, ctx.Err())
			}
		}
	}
}

// CheckConnectionDeleted returns a check that fails unless the API confirms
// that the connection *connID of the cluster *clusterID is deleted. An
// earlier step sets the IDs.
func CheckConnectionDeleted(t testing.TB, clusterID, connID *int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, err := sharedClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(t.Context(), deleteWaitTimeout)
		defer cancel()
		if err := awaitConnectionDeleted(ctx, c, *clusterID, *connID); err != nil {
			return fmt.Errorf("cannot confirm that connection %d of cluster %d is deleted: %w", *connID, *clusterID, err)
		}
		return nil
	}
}
