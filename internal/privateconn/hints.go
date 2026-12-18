package privateconn

const hintFallback = "see the connection in the ScyllaDB Cloud console, " +
	"and contact ScyllaDB Cloud support with this error code"

var hints = map[string]string{
	"080022": "contact ScyllaDB Cloud support to use private connections",
	"085018": "contact ScyllaDB Cloud support to use private connections",
	"000000": "unknown error; a common cause is a cluster created without private networking " +
		"(enable_vpc_peering = false on scylladbcloud_cluster), which cannot be turned on later",
	"000001": "too many requests; try again later",
	"000002": "the token cannot access this cluster, the cluster is not in its account, " +
		"or the token lacks permission for this action",
	"080004": "the datacenter is not ready for connections yet; apply again when it is ACTIVE",
	"080005": "the cluster is not ACTIVE; apply again when it is",
	"080015": "the API refused the connection settings; check each allowed_principals entry",
	"085023": "the API refused the connection settings; check each allowed_principals entry",
	"080019": "the connection name is not valid; use 1 to 200 characters",
	"085011": "the connection name is not valid; use 1 to 200 characters",
	"080020": "the request failed; a common cause is a datacenter on another cloud than this resource supports, " +
		"but it is also returned for service errors",
	"080023": "the cluster runs a ScyllaDB version without private connection support; " +
		"contact ScyllaDB Cloud support",
	"080032": "contact ScyllaDB Cloud support to use TLS-only private connections",
	"080033": "tls = true needs client-to-node encryption on the cluster",
	"080034": "tls = true works on CQL clusters only",
	"083003": "the service could not delete the connection",
	"085015": "the service could not update the connection; apply again, " +
		"and contact ScyllaDB Cloud support if it repeats",
	"085027": "the connection is being changed or deleted by another operation; " +
		"apply again when its status is ACTIVE",
	"085031": "an unfinished Proxy Protocol v2 change made outside Terraform blocks updates; " +
		"contact ScyllaDB Cloud support",
	"085036": "another change of this connection is still in progress; apply again when it ends",
}

// changeHint is Hint for an update or a delete. Code 000000 gets a neutral
// text there, because its create hint blames the cluster network settings.
func changeHint(code string) string {
	if code == "000000" {
		return "unknown error; " + hintFallback
	}
	return Hint(code)
}

// Hint explains an API error code in the words of this provider. A code it
// does not know gets a general text, and an empty code gets no text.
func Hint(code string) string {
	if code == "" {
		return ""
	}
	if h, ok := hints[code]; ok {
		return h
	}
	return hintFallback
}
