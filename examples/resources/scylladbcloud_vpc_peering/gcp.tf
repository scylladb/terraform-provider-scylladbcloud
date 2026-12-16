# End-to-end example for ScyllaDB Datacenter network peering on GCP.
resource "google_compute_network" "app" {
	name = "app"
	auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "app" {
	name          = "app"
	network       = google_compute_network.app.id
	region        = "us-central1"
	ip_cidr_range = "10.50.0.0/16"
}

resource "scylladbcloud_vpc_peering" "example" {
	cluster_id = 1337
	datacenter = "GCE_US_CENTRAL_1"

	peer_vpc_id      = google_compute_network.app.name
	peer_cidr_blocks = [google_compute_subnetwork.app.ip_cidr_range]
	peer_region      = "us-central1"
	peer_account_id  = "exampleproject"

	allow_cql = true
}

resource "google_compute_network_peering" "app" {
	name         = "app-peering"
	network      = google_compute_network.app.self_link
	peer_network = scylladbcloud_vpc_peering.example.network_link
}
