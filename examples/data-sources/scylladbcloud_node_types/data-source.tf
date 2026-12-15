# List the node types of the i8g family with at least 4 vCPUs that a new
# cluster can use in us-east-1.
data "scylladbcloud_node_types" "us_east_1" {
  cloud  = "AWS"
  region = "us-east-1"
}

output "large_i8g_node_types" {
  value = [
    for t in data.scylladbcloud_node_types.us_east_1.node_types : t.name
    if t.instance_family == "i8g" && t.vcpus >= 4
  ]
}
