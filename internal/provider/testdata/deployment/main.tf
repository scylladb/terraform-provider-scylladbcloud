# Reads the deployment data sources of one region. It creates nothing.

variable "cloud" {
  type = string
}

variable "region" {
  type = string
}

variable "node_type" {
  type = string
}

variable "vector_search_node_type" {
  type = string
}

variable "scylla_version" {
  type = string
}

data "scylladbcloud_regions" "test" {
  cloud = var.cloud
}

data "scylladbcloud_node_types" "test" {
  cloud  = var.cloud
  region = var.region
}

data "scylladbcloud_vector_search_node_types" "test" {
  cloud  = var.cloud
  region = var.region
}

data "scylladbcloud_scylla_versions" "test" {}

data "scylladbcloud_availability_zones" "test" {
  cloud  = var.cloud
  region = var.region
}

data "scylladbcloud_cloud_accounts" "test" {}

locals {
  versions = data.scylladbcloud_scylla_versions.test.versions
}

# The accounts of ScyllaDB have IDs below 1000.
output "only_byoa_accounts" {
  value = alltrue([for a in data.scylladbcloud_cloud_accounts.test.cloud_accounts : a.byoa_id >= 1000])
}

output "has_region" {
  value = contains([for r in data.scylladbcloud_regions.test.regions : r.name], var.region)
}

output "has_node_type" {
  value = contains([for t in data.scylladbcloud_node_types.test.node_types : t.name], var.node_type)
}

output "has_vector_search_node_type" {
  value = contains([for t in data.scylladbcloud_vector_search_node_types.test.node_types : t.name], var.vector_search_node_type)
}

output "has_scylla_version" {
  value = contains(local.versions, var.scylla_version)
}

output "has_default_version" {
  value = contains(local.versions, data.scylladbcloud_scylla_versions.test.default_version)
}

output "zone_count" {
  value = length(data.scylladbcloud_availability_zones.test.zone_ids)
}
