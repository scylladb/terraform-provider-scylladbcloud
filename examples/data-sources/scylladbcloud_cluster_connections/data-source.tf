# List the connections of a cluster.
data "scylladbcloud_cluster_connections" "example" {
  cluster_id = 1337
}

# The service names of the private links, for aws_vpc_endpoint.
output "private_link_service_names" {
  value = [
    for c in data.scylladbcloud_cluster_connections.example.connections : c.data["servicename"]
    if c.type == "AWS_PRIVATE_LINK" && c.status == "ACTIVE"
  ]
}
