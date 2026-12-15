# Read the CA certificate of the account. The read fails when the account
# has no CA certificate.
data "scylladbcloud_account_certificate" "current" {}

# Write the certificate to a file for the CQL clients.
resource "local_file" "account_ca" {
  filename = "${path.module}/account-ca.pem"
  content  = data.scylladbcloud_account_certificate.current.ca_certificate
}
