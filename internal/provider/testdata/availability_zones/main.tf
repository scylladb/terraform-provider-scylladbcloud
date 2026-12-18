# Lists the zones of a region, all and for one node type. It creates nothing.

data "scylladbcloud_availability_zones" "all" {
  cloud  = "AWS"
  region = "us-east-1"
}

data "scylladbcloud_availability_zones" "node_type" {
  cloud     = "AWS"
  region    = "us-east-1"
  node_type = "i8g.large"
}

locals {
  all       = data.scylladbcloud_availability_zones.all.zone_ids
  node_type = data.scylladbcloud_availability_zones.node_type.zone_ids
}

output "has_zones" {
  value = length(local.node_type) > 0
}

output "has_fewer_zones" {
  value = length(local.node_type) < length(local.all)
}

output "zones_in_region" {
  value = length(setsubtract(local.node_type, local.all)) == 0
}
