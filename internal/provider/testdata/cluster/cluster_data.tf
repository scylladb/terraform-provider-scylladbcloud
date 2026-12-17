# Optional reads of the cluster of main.tf with the cluster data sources.
# testdata/cluster_last_release has no copy of this file, because the last
# release does not have these data sources.

variable "read_cluster_data" {
  type    = bool
  default = false
}

data "scylladbcloud_cluster" "by_name" {
  count = var.read_cluster_data ? 1 : 0

  name = scylladbcloud_cluster.test.name
}

data "scylladbcloud_clusters" "test" {
  count = var.read_cluster_data ? 1 : 0

  name_regex = "^${scylladbcloud_cluster.test.name}$"
  status     = scylladbcloud_cluster.test.status
}
