# An X Cloud cluster, which scales by policy instead of a node type.

variable "name" {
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

resource "scylladbcloud_cluster" "test" {
  name                  = var.name
  cloud                 = "AWS"
  region                = "us-east-1"
  cidr_block            = "10.0.1.0/24"
  enable_dns            = true
  backup_retention_days = 0
  replication_factor    = var.replication_factor
  availability_zone_ids = var.availability_zone_ids
  scaling {
    instance_families = ["i4i"]
    storage_policy {
      min_gb             = 500
      target_utilization = 0.75
    }
    vcpu_policy {
      min = 8
    }
  }

  encryption_at_rest {
    enabled = false
  }
}
