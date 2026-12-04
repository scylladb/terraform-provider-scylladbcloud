# The cluster as provider 1.9 creates it. 1.9 is the last release with the
# v1 schema, which has node_count instead of min_nodes. The upgrade test then
# plans the cluster with the local build.
#
# A dev_overrides entry for scylladb/scylladbcloud in ~/.terraformrc wins
# over this version pin and silently tests the local build against itself.

terraform {
  required_providers {
    scylladbcloud = {
      source  = "scylladb/scylladbcloud"
      version = "1.9"
    }
  }
}

# The test framework uses the provider of this file only when the file has a
# provider block. The provider reads its settings from the environment.
provider "scylladbcloud" {}

variable "name" {
  type = string
}

variable "cidr_block" {
  type = string
}

resource "scylladbcloud_cluster" "test" {
  name       = var.name
  cloud      = "AWS"
  region     = "us-east-1"
  node_type  = "i4i.large"
  node_count = 3
  cidr_block = var.cidr_block
  enable_dns = true
}
