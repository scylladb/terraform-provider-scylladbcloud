# List the availability zones of us-east-1 where a new cluster can use i8g.large nodes.
data "scylladbcloud_availability_zones" "us_east_1" {
  cloud     = "AWS"
  region    = "us-east-1"
  node_type = "i8g.large"
}

output "zone_ids" {
  value = data.scylladbcloud_availability_zones.us_east_1.zone_ids
}
