# An X Cloud cluster, which scales by policy instead of a node type.
# testdata/cluster_xcloud_last_release has a copy of this file. Keep the two
# the same.

variable "name" {
  type = string
}

variable "cidr_block" {
  type = string
}

variable "replication_factor" {
  type    = number
  default = null
}

# The number of zones must not be more than the replication factor.
variable "availability_zone_ids" {
  type    = set(string)
  default = ["use1-az2", "use1-az4", "use1-az6"]
}

variable "min_gb" {
  type    = number
  default = 500
}

variable "target_utilization" {
  type    = number
  default = 0.75
}

variable "vcpu_min" {
  type    = number
  default = 8
}

resource "scylladbcloud_cluster" "test" {
  name                  = var.name
  cloud                 = "AWS"
  region                = "us-east-1"
  cidr_block            = var.cidr_block
  enable_dns            = true
  backup_retention_days = 0
  replication_factor    = var.replication_factor
  availability_zone_ids = var.availability_zone_ids
  scaling {
    instance_families = ["i4i"]
    storage_policy {
      min_gb             = var.min_gb
      target_utilization = var.target_utilization
    }
    vcpu_policy {
      min = var.vcpu_min
    }
  }

  encryption_at_rest {
    enabled = false
  }
}
