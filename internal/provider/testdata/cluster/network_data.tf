# Optional reads of the VPC peerings and the connections of the cluster of
# main.tf. testdata/cluster_last_release has no copy of this file, because
# the last release does not have these data sources.

variable "read_network_data" {
  type    = bool
  default = false
}

data "scylladbcloud_vpc_peerings" "test" {
  count = var.read_network_data ? 1 : 0

  cluster_id = scylladbcloud_cluster.test.cluster_id

  depends_on = [scylladbcloud_vpc_peering.test]
}

data "scylladbcloud_cluster_connections" "test" {
  count = var.read_network_data ? 1 : 0

  cluster_id = scylladbcloud_cluster.test.cluster_id

  depends_on = [scylladbcloud_cluster_connection.test]
}
