package acctest

import (
	"fmt"
	"sync"

	sdkacctest "github.com/hashicorp/terraform-plugin-testing/helper/acctest"
)

// Prefix starts the name of each resource that the acceptance tests create.
// The sweepers delete only resources with this prefix.
const Prefix = "tf-acc-test-"

// RandomName returns a new name for a test resource: Prefix, the purpose of
// the test and a random suffix, for example "tf-acc-test-basic-aws-x62svfkq".
func RandomName(purpose string) string {
	return Prefix + purpose + "-" + sdkacctest.RandString(8)
}

// ClusterCIDRs is the range of the CIDR blocks of the test clusters. A peer
// VPC or a network behind a transit gateway must not overlap it.
const ClusterCIDRs = "10.0.0.0/16"

// SlowTestClusterCIDR is the last /23 in ClusterCIDRs. ClusterCIDR never
// returns it. It is for the cluster of the test that the acceptance workflow
// runs in its own process, at the same time as the other tests.
const SlowTestClusterCIDR = "10.0.254.0/23"

var (
	clusterCIDRsMu sync.Mutex
	clusterCIDRs   = map[string]string{}
)

// ClusterCIDR returns the CIDR block of the test cluster with this name.
// Each name gets its own /23 in ClusterCIDRs, so that the clusters of the
// parallel tests of one test binary do not overlap. A /23 has room for 8
// racks of a /26 each. Each binary starts again at 10.0.0.0/23, so two runs
// at the same time on one account can overlap. The acceptance workflow runs
// one job at a time for each account. A full run in that job has a second
// binary, and its cluster uses SlowTestClusterCIDR. A second call with the
// same name returns the same block, because cidr_block forces a new cluster.
func ClusterCIDR(name string) string {
	clusterCIDRsMu.Lock()
	defer clusterCIDRsMu.Unlock()
	if cidr, ok := clusterCIDRs[name]; ok {
		return cidr
	}
	n := len(clusterCIDRs)
	if n >= 127 {
		panic(fmt.Sprintf("no free cluster CIDR block in %s for %q", ClusterCIDRs, name))
	}
	cidr := fmt.Sprintf("10.0.%d.0/23", 2*n)
	clusterCIDRs[name] = cidr
	return cidr
}
