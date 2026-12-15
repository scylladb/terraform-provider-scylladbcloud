# List the ScyllaDB versions that a new cluster can run.
data "scylladbcloud_scylla_versions" "all" {}

output "scylla_versions" {
  value = data.scylladbcloud_scylla_versions.all.versions
}

output "default_scylla_version" {
  value = data.scylladbcloud_scylla_versions.all.default_version
}
