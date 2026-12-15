# List the vector search node types with at least 16 GiB of memory in the
# region of a cluster.
resource "scylladbcloud_cluster" "example" {
  name       = "example"
  cloud      = "AWS"
  region     = "us-east-1"
  node_type  = "i8g.large"
  min_nodes  = 3
  cidr_block = "172.31.0.0/16"
}

data "scylladbcloud_vector_search_node_types" "example" {
  cloud  = scylladbcloud_cluster.example.cloud
  region = scylladbcloud_cluster.example.region
}

output "vector_search_node_types" {
  value = [
    for t in data.scylladbcloud_vector_search_node_types.example.node_types : t.name
    if t.memory_mib >= 16384
  ]
}
