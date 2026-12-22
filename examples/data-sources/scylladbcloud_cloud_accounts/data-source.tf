# List your cloud accounts (BYOA) in ScyllaDB Cloud.
data "scylladbcloud_cloud_accounts" "all" {}

# Create a cluster in your AWS account 123456789012.
resource "scylladbcloud_cluster" "example" {
  name       = "my-cluster"
  cloud      = "AWS"
  region     = "us-east-1"
  node_type  = "i4i.large"
  min_nodes  = 3
  cidr_block = "172.31.0.0/16"

  # With [0], the plan fails if no account matches. Do not use one() here: it
  # gives null, and then the cluster does not run in your account.
  byoa_id = [
    for a in data.scylladbcloud_cloud_accounts.all.cloud_accounts : a.byoa_id
    if a.external_id == "123456789012" && a.status == "ACTIVE"
  ][0]
}
