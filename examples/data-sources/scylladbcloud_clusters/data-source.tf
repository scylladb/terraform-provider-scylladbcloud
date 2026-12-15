# List the ACTIVE clusters whose name starts with "prod-".
data "scylladbcloud_clusters" "prod" {
  name_regex = "^prod-"
  status     = "ACTIVE"
}

# Read the datacenters and the nodes of each cluster in the list.
data "scylladbcloud_cluster" "prod" {
  for_each = toset([for c in data.scylladbcloud_clusters.prod.clusters : tostring(c.cluster_id)])

  cluster_id = each.key
}

output "prod_cluster_ids" {
  value = data.scylladbcloud_clusters.prod.clusters[*].cluster_id
}
