# Optional resources on the cluster of main.tf. A test turns them on with
# variables, so that it can check them without a cluster of its own. Each
# cluster costs about 25 minutes. By default, none of them exists.
# testdata/cluster_last_release has a copy of this file. Keep the two the
# same, except for the resources that the last release does not have.

variable "allowlist_cidr" {
  type    = string
  default = null
}

variable "read_cql_auth" {
  type    = bool
  default = false
}

# A VPC in the account of account_id, in peer_region or, by default, in the
# region of the cluster.
variable "peer" {
  type = object({
    vpc_id     = string
    account_id = string
    cidr       = string
  })
  default = null
}

variable "peer_region" {
  type    = string
  default = null
}

# An AWS transit gateway in the region of the cluster, shared with ScyllaDB
# Cloud by the RAM share in ram_arn. cidr is the network behind it.
variable "tgw" {
  type = object({
    id      = string
    ram_arn = string
    cidr    = string
  })
  default = null
}

resource "scylladbcloud_allowlist_rule" "test" {
  count = var.allowlist_cidr == null ? 0 : 1

  cluster_id = scylladbcloud_cluster.test.cluster_id
  cidr_block = var.allowlist_cidr
}

data "scylladbcloud_cql_auth" "test" {
  count = var.read_cql_auth ? 1 : 0

  cluster_id = scylladbcloud_cluster.test.cluster_id
  datacenter = scylladbcloud_cluster.test.datacenter
}

resource "scylladbcloud_vpc_peering" "test" {
  count = var.peer == null ? 0 : 1

  cluster_id       = scylladbcloud_cluster.test.cluster_id
  datacenter       = scylladbcloud_cluster.test.datacenter
  peer_vpc_id      = var.peer.vpc_id
  peer_cidr_blocks = [var.peer.cidr]
  peer_region      = coalesce(var.peer_region, var.region)
  peer_account_id  = var.peer.account_id
  allow_cql        = true
}

resource "scylladbcloud_cluster_connection" "test" {
  count = var.tgw == null ? 0 : 1

  cluster_id = scylladbcloud_cluster.test.cluster_id
  datacenter = scylladbcloud_cluster.test.datacenter
  name       = var.name
  type       = "AWS_TGW_ATTACHMENT"
  cidrlist   = [var.tgw.cidr]
  data = {
    tgwid  = var.tgw.id
    ramarn = var.tgw.ram_arn
  }
}

# Vector search nodes in the datacenter of the cluster. The last release
# does not have this resource.
variable "vector_search" {
  type = object({
    node_count = number
    node_type  = string
  })
  default = null
}

resource "scylladbcloud_vector_search" "test" {
  count = var.vector_search == null ? 0 : 1

  cluster_id = scylladbcloud_cluster.test.cluster_id
  datacenter = scylladbcloud_cluster.test.datacenter
  node_count = var.vector_search.node_count
  node_type  = var.vector_search.node_type
}
