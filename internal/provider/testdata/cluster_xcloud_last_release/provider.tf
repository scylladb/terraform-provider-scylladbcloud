# The X Cloud cluster of testdata/cluster_xcloud, as the last provider release
# on the Terraform Registry creates it. The upgrade test then plans
# testdata/cluster_xcloud with the local build and the same variables.
#
# main.tf is a copy of testdata/cluster_xcloud/main.tf. Keep the two the
# same, but leave out an argument that the last release does not know. Add
# it after the release.
#
# A dev_overrides entry for scylladb/scylladbcloud in ~/.terraformrc wins
# over the registry and silently tests the local build against itself.

terraform {
  required_providers {
    # No version constraint, so Terraform installs the last release.
    scylladbcloud = {
      source = "scylladb/scylladbcloud"
    }
  }
}

# The test framework uses the provider of this file only when the file has a
# provider block. The provider reads its settings from the environment.
provider "scylladbcloud" {}
