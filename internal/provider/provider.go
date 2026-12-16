package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/account"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/allowlistrule"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/cluster"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/connection"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/cqlauth"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/deployment"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/notificationemails"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/serverless"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/stack"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/vectorsearch"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/vpcpeering"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	v2scylla "github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/v2"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"golang.org/x/net/http/httpguts"
)

var defaultEndpoint = "https://api.cloud.scylladb.com"

func envToken() string {
	return os.Getenv("SCYLLADB_CLOUD_TOKEN")
}

func envEndpoint() string {
	return os.Getenv("SCYLLADB_CLOUD_ENDPOINT")
}

func envTrace() string {
	return os.Getenv("SCYLLADB_CLOUD_TRACE")
}

func New(context.Context) *schema.Provider {
	p := &schema.Provider{
		Schema: map[string]*schema.Schema{
			"endpoint": {
				Type:        schema.TypeString,
				Optional:    true,
				Default:     nonempty(envEndpoint(), defaultEndpoint),
				Description: "URL of the Scylla Cloud endpoint.",
			},
			"token": {
				Type:      schema.TypeString,
				Optional:  true,
				Sensitive: true,
				Default:   envToken(),
				ValidateDiagFunc: func(v any, _ cty.Path) diag.Diagnostics {
					if tok, ok := v.(string); !ok || tok == "" {
						return diag.Diagnostics{{
							Severity: diag.Error,
							Summary:  "token is required",
							Detail:   "A token must be provided to authenticate with the Scylla Cloud API.",
						}}
					}
					return nil
				},
				Description: "Bearer token used to authenticate with the API.",
			},
			"metadata": {
				Type:     schema.TypeBool,
				Optional: true,
				Default:  true,
				Description: "Whether to load the deployment metadata and the account ID when the provider starts. " +
					"Keep the default. Version 2.0.0 removes this argument.",
				Deprecated: `"metadata" is deprecated, and version 2.0.0 removes it. Remove it from the provider configuration.`,
			},
			"trace": {
				Type:     schema.TypeString,
				Optional: true,
				Default:  envTrace(),
				ValidateDiagFunc: func(v any, _ cty.Path) diag.Diagnostics {
					trace, ok := v.(string)
					if !ok || trace == "" {
						return nil
					}
					if !httpguts.ValidHeaderFieldValue(trace) {
						return diag.Diagnostics{{
							Severity: diag.Error,
							Summary:  "invalid trace value",
							Detail: "The trace value must be a valid HTTP header value " +
								"(no control characters such as CR/LF).",
						}}
					}
					return nil
				},
				Description: "Internal correlation ID attached to every ScyllaDB Cloud API " +
					"call. It can be set with SCYLLADB_CLOUD_TRACE and is normally supplied " +
					"by ScyllaDB Cloud tooling. A random ID is generated when unset.",
			},
		},

		DataSourcesMap: map[string]*schema.Resource{
			"scylladbcloud_cluster":                  requireMetadataDataSource(cluster.DataSourceCluster()),
			"scylladbcloud_clusters":                 requireMetadataDataSource(cluster.DataSourceClusters()),
			"scylladbcloud_cql_auth":                 requireMetadataDataSource(cqlauth.DataSourceCQLAuth()),
			"scylladbcloud_serverless_bundle":        requireMetadataDataSource(serverless.DataSourceServerlessBundle()),
			"scylladbcloud_regions":                  requireMetadataDataSource(deployment.DataSourceRegions()),
			"scylladbcloud_node_types":               requireMetadataDataSource(deployment.DataSourceNodeTypes()),
			"scylladbcloud_vector_search_node_types": requireMetadataDataSource(deployment.DataSourceVectorSearchNodeTypes()),
			"scylladbcloud_scylla_versions":          requireMetadataDataSource(deployment.DataSourceScyllaVersions()),
			"scylladbcloud_availability_zones":       requireMetadataDataSource(deployment.DataSourceAvailabilityZones()),
			"scylladbcloud_account":                  requireMetadataDataSource(account.DataSourceAccount()),
			"scylladbcloud_account_certificate":      requireMetadataDataSource(account.DataSourceAccountCertificate()),
			"scylladbcloud_cloud_accounts":           requireMetadataDataSource(deployment.DataSourceCloudAccounts()),
			"scylladbcloud_vpc_peerings":             requireMetadataDataSource(vpcpeering.DataSourceVPCPeerings()),
			"scylladbcloud_cluster_connections":      requireMetadataDataSource(connection.DataSourceClusterConnections()),
		},

		ResourcesMap: map[string]*schema.Resource{
			"scylladbcloud_cluster":             requireMetadata(cluster.ResourceCluster()),
			"scylladbcloud_allowlist_rule":      requireMetadata(allowlistrule.ResourceAllowlistRule()),
			"scylladbcloud_vpc_peering":         requireMetadata(vpcpeering.ResourceVPCPeering()),
			"scylladbcloud_serverless_cluster":  requireMetadata(serverless.ResourceServerlessCluster()),
			"scylladbcloud_cluster_connection":  requireMetadata(connection.ResourceClusterConnection()),
			"scylladbcloud_vector_search":       requireMetadata(vectorsearch.ResourceVectorSearch()),
			"scylladbcloud_notification_emails": requireMetadata(notificationemails.ResourceNotificationEmails()),
			// The internal Stacks automation uses this resource with
			// metadata = false. It sends no request with the account ID.
			"scylladbcloud_stack": stack.ResourceStack(),
		},
	}

	p.ConfigureContextFunc = func(ctx context.Context, d *schema.ResourceData) (interface{}, diag.Diagnostics) {
		return configure(ctx, p, d)
	}

	return p
}

func configure(ctx context.Context, p *schema.Provider, d *schema.ResourceData) (*scylla.Client, diag.Diagnostics) {
	var (
		endpoint = d.Get("endpoint").(string)
		token    = d.Get("token").(string)
		metadata = d.Get("metadata").(bool)
	)

	// A trace supplied in the configuration or via SCYLLADB_CLOUD_TRACE matches
	// the trace already recorded for the stack, so it is preferred over a
	// generated one.
	trace, err := v2scylla.TraceOrNew(d.Get("trace").(string))
	if err != nil {
		return nil, diagerr.Errorf(fmt.Errorf("cannot make a trace ID: %w", err), "Cannot configure the provider")
	}

	tflog.Info(ctx, "using external trace id for ScyllaDB Cloud API calls", map[string]any{
		"trace": trace,
	})

	c, err := scylla.NewClient(endpoint, token, scylla.UserAgent(p.TerraformVersion), trace, metadata)
	if err != nil {
		return nil, diagerr.Errorf(err, "Cannot connect to the ScyllaDB Cloud API at %s", endpoint)
	}

	return c, nil
}

func nonempty[T comparable](t ...T) T {
	var zero T
	for _, v := range t {
		if v != zero {
			return v
		}
	}
	return zero
}
