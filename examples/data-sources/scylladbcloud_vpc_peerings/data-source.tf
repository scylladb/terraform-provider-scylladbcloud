# List the VPC peerings of a cluster.
data "scylladbcloud_vpc_peerings" "example" {
  cluster_id = 1337
}

# The peerings that the peer side must still accept (AWS) or create (GCP).
output "pending_peerings" {
  value = [
    for p in data.scylladbcloud_vpc_peerings.example.vpc_peerings : p.connection_id
    if p.status == "PENDING_ACCEPTANCE"
  ]
}
