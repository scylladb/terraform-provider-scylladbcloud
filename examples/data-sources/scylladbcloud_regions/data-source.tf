# List the AWS regions where ScyllaDB Cloud can deploy a cluster.
data "scylladbcloud_regions" "aws" {
  cloud = "AWS"
}

output "aws_regions" {
  value = [for r in data.scylladbcloud_regions.aws.regions : r.name]
}
