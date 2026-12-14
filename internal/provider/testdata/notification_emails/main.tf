# The notification emails of the account of the test token.

variable "emails" {
  type = list(string)
}

resource "scylladbcloud_notification_emails" "test" {
  emails = var.emails
}
