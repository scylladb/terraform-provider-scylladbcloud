package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// metadataOffAttrs are the attributes of each resource and data source in
// the test. They point at the cluster that the test serves, so that the
// functions get as far as they can.
var metadataOffAttrs = map[string]map[string]any{
	"scylladbcloud_cluster": {
		"name":      "cluster-3",
		"cloud":     "AWS",
		"region":    scyllatest.AWSRegion,
		"node_type": scyllatest.InstanceType,
		"min_nodes": 3,
	},
	"scylladbcloud_allowlist_rule": {
		"cluster_id": 3,
		"cidr_block": "10.0.0.0/16",
	},
	"scylladbcloud_vpc_peering": {
		"cluster_id":       3,
		"datacenter":       "AWS_US_EAST_1",
		"peer_vpc_id":      "vpc-1",
		"peer_region":      "us-east-1",
		"peer_account_id":  "123456789012",
		"peer_cidr_blocks": []any{"172.31.0.0/16"},
	},
	"scylladbcloud_serverless_cluster": {
		"name": "serverless",
	},
	"scylladbcloud_cluster_connection": {
		"cluster_id": 3,
		"name":       "tgw",
		"datacenter": "AWS_US_EAST_1",
		"type":       "AWS_TGW_ATTACHMENT",
		"cidrlist":   []any{"10.0.0.0/16"},
		"data":       map[string]any{"tgwid": "tgw-1", "ramarn": "arn:aws:ram::1:resource-share/1"},
	},
	"scylladbcloud_vector_search": {
		"cluster_id": 3,
		"datacenter": "AWS_US_EAST_1",
		"node_count": 2,
		"node_type":  "r7g.large",
	},
	"scylladbcloud_notification_emails": {
		"emails": []any{"ops@example.com"},
	},
	"data.scylladbcloud_cluster": {
		"cluster_id": 3,
	},
	"data.scylladbcloud_clusters": {},
	"data.scylladbcloud_cql_auth": {
		"cluster_id": 3,
	},
	"data.scylladbcloud_serverless_bundle": {
		"cluster_id": 3,
	},
	"data.scylladbcloud_regions":                  {"cloud": "AWS"},
	"data.scylladbcloud_node_types":               {"cloud": "AWS", "region": scyllatest.AWSRegion},
	"data.scylladbcloud_vector_search_node_types": {"cloud": "AWS", "region": scyllatest.AWSRegion},
	"data.scylladbcloud_scylla_versions":          {},
	"data.scylladbcloud_availability_zones":       {"cloud": "AWS", "region": scyllatest.AWSRegion},
	"data.scylladbcloud_account":                  {},
	"data.scylladbcloud_account_certificate":      {},
	"data.scylladbcloud_cloud_accounts":           {},
	"data.scylladbcloud_vpc_peerings":             {"cluster_id": 3},
	"data.scylladbcloud_cluster_connections":      {"cluster_id": 3},
}

// configureWithoutMetadata configures the provider with metadata = false
// against srv and with the API token token, as the internal Stacks
// automation does.
func configureWithoutMetadata(t *testing.T, srv *scyllatest.Server, token string) (*schema.Provider, *scylla.Client) {
	t.Helper()
	p := New(context.Background())
	diags := p.Configure(context.Background(), terraform.NewResourceConfigRaw(map[string]any{
		"endpoint": srv.URL,
		"token":    token,
		"metadata": false,
	}))
	require.False(t, diags.HasError(), "%v", diags)
	return p, p.Meta().(*scylla.Client)
}

// hook is one function of a resource that Terraform calls.
type hook struct {
	name string
	run  func(ctx context.Context, c *scylla.Client) error
}

// hooks returns the plan, create, read, update, delete, import and state
// upgrade functions of r, with d or attrs as their data. Only a managed
// resource has a plan: Terraform reads a data source at plan.
func hooks(t *testing.T, r *schema.Resource, managed bool, d *schema.ResourceData, attrs map[string]any) []hook {
	var out []hook
	if managed {
		out = append(out, hook{"plan", func(_ context.Context, c *scylla.Client) error {
			_, err := providertest.Plan(t, r, c, nil, attrs)
			return err
		}})
	}

	type crudFunc = func(context.Context, *schema.ResourceData, any) diag.Diagnostics
	crud := []struct {
		name               string
		context, noTimeout crudFunc
	}{
		{"create", r.CreateContext, r.CreateWithoutTimeout},
		{"read", r.ReadContext, r.ReadWithoutTimeout},
		{"update", r.UpdateContext, r.UpdateWithoutTimeout},
		{"delete", r.DeleteContext, r.DeleteWithoutTimeout},
	}

	for _, op := range crud {
		name, f := op.name, op.context
		if op.noTimeout != nil {
			f = op.noTimeout
		}
		if f == nil {
			continue
		}
		out = append(out, hook{name, func(ctx context.Context, c *scylla.Client) error {
			return diagErr(f(ctx, d, c))
		}})
	}
	if r.Importer != nil && r.Importer.StateContext != nil {
		out = append(out, hook{"import", func(ctx context.Context, c *scylla.Client) error {
			_, err := r.Importer.StateContext(ctx, d, c)
			return err
		}})
	}
	for _, u := range r.StateUpgraders {
		out = append(out, hook{fmt.Sprintf("upgrade from version %d", u.Version), func(ctx context.Context, c *scylla.Client) error {
			state := map[string]any{"id": "3"}
			for k, v := range attrs {
				state[k] = v
			}
			_, err := u.Upgrade(ctx, state, c)
			return err
		}})
	}
	return out
}

func diagErr(diags diag.Diagnostics) error {
	for _, d := range diags {
		if d.Severity == diag.Error {
			return errors.New(d.Summary + ": " + d.Detail)
		}
	}
	return nil
}

// callHook runs h and turns a panic into a test failure with the stack, so
// that one panic does not hide the others.
func callHook(t *testing.T, h hook, c *scylla.Client) (err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s panics: %v\n%s", h.name, r, debug.Stack())
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return h.run(context.Background(), c)
}

// With metadata = false in the provider configuration, the client has no
// deployment metadata and no account ID. Each resource and data source that
// needs them, which is all but scylladbcloud_stack, must fail with
// errNoMetadata, which tells the user to remove metadata = false.
// It must not panic, and it must not send a request with account ID 0: a
// delete would then find nothing, and remove the cluster from the state
// while it still runs.
func TestMetadataOff(t *testing.T) {
	t.Parallel()

	// A data source can have the name of a resource, so its key has the
	// prefix "data.".
	p := New(context.Background())
	var keys []string
	for name := range p.ResourcesMap {
		if name != "scylladbcloud_stack" {
			keys = append(keys, name)
		}
	}
	for name := range p.DataSourcesMap {
		keys = append(keys, "data."+name)
	}

	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			attrs, ok := metadataOffAttrs[key]
			require.True(t, ok, "metadataOffAttrs has no attributes for %s", key)

			srv := scyllatest.New(t)
			p, c := configureWithoutMetadata(t, srv, "test")
			name, isData := strings.CutPrefix(key, "data.")
			r := p.ResourcesMap[name]
			if isData {
				r = p.DataSourcesMap[name]
			}

			// The fake API answers for account scyllatest.AccountID only.
			// With that ID the requests reach their routes, and the code
			// that runs after them can show its use of the metadata.
			c.AccountID = scyllatest.AccountID
			cl := scyllatest.Cluster(3)
			cl.VPCPeeringList = []model.VPCPeering{{ID: 3, ExternalID: "3"}}
			srv.ServeCluster(cl)
			account := fmt.Sprintf("/account/%d", scyllatest.AccountID)
			srv.Reply(http.MethodGet, account+"/clusters",
				map[string][]model.ClusterSummary{"clusters": {{ID: 3, DCCount: 1}}})
			srv.Reply(http.MethodGet, account+"/cluster/3/dcs", model.Datacenters{Datacenters: cl.Datacenters})
			// The read wants the create request of the cluster. The update
			// waits until no request is in progress.
			srv.Handle(http.MethodGet, account+"/cluster/3/request", func(r *http.Request, _ []byte) scyllatest.Response {
				if r.URL.Query().Get("status") != "" {
					return scyllatest.Response{Data: []model.ClusterRequest{}}
				}
				return scyllatest.Response{Data: []model.ClusterRequest{{ID: 11, ClusterID: 3, Status: "COMPLETED"}}}
			})

			d := schema.TestResourceDataRaw(t, r.Schema, attrs)
			d.SetId("3")
			hs := hooks(t, r, !isData, d, attrs)
			require.NotEmpty(t, hs, "no functions to check for %s", name)
			for _, h := range hs {
				err := callHook(t, h, c)
				if err == nil || !strings.Contains(err.Error(), errNoMetadata.Error()) {
					t.Errorf("%s: got error %v, want %v", h.name, err, errNoMetadata)
				}
			}
			for _, call := range srv.Calls() {
				t.Errorf("unexpected request %s %s", call.Method, call.Path)
			}
		})
	}
}

// The internal Stacks automation uses scylladbcloud_stack with
// metadata = false, so the resource that the provider registers must work
// without the metadata.
func TestMetadataOffStack(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Handle(http.MethodPost, "/", func(*http.Request, []byte) scyllatest.Response {
		return scyllatest.Response{}
	})
	p, c := configureWithoutMetadata(t, srv, "stack-1:secret")
	r := p.ResourcesMap["scylladbcloud_stack"]

	state, diags := providertest.Apply(t, r, c, nil, map[string]any{"attributes": map[string]any{"network": "a"}})
	require.False(t, diags.HasError(), "%v", diags)
	_, diags = providertest.Read(t, r, c, state)
	require.False(t, diags.HasError(), "%v", diags)
	require.False(t, providertest.Destroy(t, r, c, state).HasError())
}
