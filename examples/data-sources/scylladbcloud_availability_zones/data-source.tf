# List the availability zones that a new cluster can use in us-east-1.
data "scylladbcloud_availability_zones" "us_east_1" {
  cloud  = "AWS"
  region = "us-east-1"
}

output "zone_ids" {
  value = data.scylladbcloud_availability_zones.us_east_1.zone_ids
}
