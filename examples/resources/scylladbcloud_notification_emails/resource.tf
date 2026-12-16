# Send the notifications of all clusters of the account to these addresses.
resource "scylladbcloud_notification_emails" "example" {
  emails = [
    "ops@example.com",
    "On-call Team <oncall@example.com>",
  ]
}
