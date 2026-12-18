# Read the account of the API token.
data "scylladbcloud_account" "current" {}

output "account_id" {
  value = data.scylladbcloud_account.current.account_id
}

output "account_name" {
  value = data.scylladbcloud_account.current.name
}

# Show a warning when the API token can only read.
check "token_can_write" {
  assert {
    condition     = data.scylladbcloud_account.current.role != "VIEWER"
    error_message = "The API token has the VIEWER role. It can only read."
  }
}
