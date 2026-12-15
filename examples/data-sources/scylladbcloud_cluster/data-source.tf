# Read a cluster by its name. Use cluster_id instead to read it by its ID.
data "scylladbcloud_cluster" "example" {
  name = "my-cluster"
}

# Peer a VPC with the first datacenter of the cluster.
resource "scylladbcloud_vpc_peering" "example" {
  cluster_id       = data.scylladbcloud_cluster.example.cluster_id
  datacenter       = data.scylladbcloud_cluster.example.datacenters[0].name
  peer_vpc_id      = "vpc-1234"
  peer_cidr_blocks = ["192.168.0.0/16"]
  peer_region      = "us-east-1"
  peer_account_id  = "123456789012"
  allow_cql        = true
}

output "node_private_ips" {
  value = data.scylladbcloud_cluster.example.nodes[*].private_ip
}
