# An AWS cluster with a VPC peering that the peer account accepts. Only an
# accepted peering can change its CIDR blocks in place. The AWS provider
# reads the credentials of the peer account from the environment.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = var.region
}

variable "name" {
  type = string
}

variable "region" {
  type = string
}

variable "cidr_block" {
  type = string
}

# A VPC in the account of account_id, in the region of the cluster.
variable "peer" {
  type = object({
    vpc_id     = string
    account_id = string
  })
}

variable "peer_cidr_blocks" {
  type = list(string)
}

resource "scylladbcloud_cluster" "test" {
  name                  = var.name
  cloud                 = "AWS"
  region                = var.region
  node_type             = "i4i.large"
  min_nodes             = 3
  cidr_block            = var.cidr_block
  enable_dns            = true
  backup_retention_days = 0
}

resource "scylladbcloud_vpc_peering" "test" {
  cluster_id       = scylladbcloud_cluster.test.cluster_id
  datacenter       = scylladbcloud_cluster.test.datacenter
  peer_vpc_id      = var.peer.vpc_id
  peer_cidr_blocks = var.peer_cidr_blocks
  peer_region      = var.region
  peer_account_id  = var.peer.account_id
  allow_cql        = true
}

resource "aws_vpc_peering_connection_accepter" "test" {
  vpc_peering_connection_id = scylladbcloud_vpc_peering.test.connection_id
  auto_accept               = true

  # ScyllaDB Cloud tags the peering. A peer VPC in the account of the
  # cluster sees these tags.
  lifecycle {
    ignore_changes = [tags]
  }
}
