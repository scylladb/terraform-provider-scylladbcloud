# Add 2 vector search nodes to the datacenter of a cluster.
resource "scylladbcloud_cluster" "example" {
  name       = "vector-search-example"
  cloud      = "AWS"
  region     = "us-east-1"
  node_type  = "i4i.large"
  min_nodes  = 3
  cidr_block = "172.31.0.0/16"
  enable_dns = true
}

resource "scylladbcloud_vector_search" "example" {
  cluster_id = scylladbcloud_cluster.example.cluster_id
  datacenter = scylladbcloud_cluster.example.datacenter
  node_count = 2
  node_type  = "r7g.large"
}
