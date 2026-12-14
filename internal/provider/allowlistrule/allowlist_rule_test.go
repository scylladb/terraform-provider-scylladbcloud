package allowlistrule

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const (
	rulesPath = "/account/1/cluster/3/network/firewall/allowed"
	rulePath  = rulesPath + "/57"
)

func ruleConfig() map[string]any {
	return map[string]any{"cluster_id": 3, "cidr_block": "192.0.2.20/32"}
}

// The API answers a create with every rule of the cluster.
func TestCreateRule(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodPost, rulesPath, []model.AllowedIP{
		{ID: 56, ClusterID: 3, Address: "198.51.100.0/24"},
		{ID: 57, ClusterID: 3, Address: "192.0.2.20/32"},
	})

	state, diags := providertest.Apply(t, ResourceAllowlistRule(), srv.Client(t), nil, ruleConfig())

	require.False(t, diags.HasError(), "%v", diags)
	posts := srv.CallsTo(http.MethodPost, rulesPath)
	require.Len(t, posts, 1)
	require.JSONEq(t, `{"ipAddress":"192.0.2.20/32"}`, string(posts[0].Body))
	require.Equal(t, "57", state.ID)
	require.Equal(t, "57", state.Attributes["rule_id"])
}

func TestCreateRuleErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		reply       scyllatest.Response
		wantSummary string
		wantDetail  string
	}{
		{
			name:        "rule not in the reply",
			reply:       scyllatest.Response{Data: []model.AllowedIP{{ID: 56, Address: "198.51.100.0/24"}}},
			wantSummary: "Cannot find the new allowlist rule 192.0.2.20/32 of cluster 3",
			wantDetail:  "the API reply does not have the rule\n\n" + diagerr.Retry,
		},
		{
			name:        "API rejects the create",
			reply:       scyllatest.Response{Error: "080003"},
			wantSummary: "Cannot create allowlist rule 192.0.2.20/32 for cluster 3",
			wantDetail: "API error 080003: Firewall rule already exist\n\n" +
				"Correct the problem that the API error shows. Then try again. " +
				"If the error continues, contact ScyllaDB Cloud support and give them error code 080003.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodPost, rulesPath, tt.reply)

			state, diags := providertest.Apply(t, ResourceAllowlistRule(), srv.Client(t), nil, ruleConfig())

			require.Len(t, diags, 1)
			require.Equal(t, tt.wantSummary, diags[0].Summary)
			require.Equal(t, tt.wantDetail, diags[0].Detail)
			require.Nil(t, state)
			require.Len(t, srv.CallsTo(http.MethodPost, rulesPath), 1)
		})
	}
}

// The API stores the network of a CIDR block with host bits: 10.0.1.5/24
// becomes 10.0.1.0/24. The create must find the rule, and the plan after the
// read must have no change.
func TestCreateRuleWithHostBits(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodPost, rulesPath, []model.AllowedIP{{ID: 57, ClusterID: 3, Address: "10.0.1.0/24"}})
	srv.Reply(http.MethodGet, "/account/1/clusters", map[string][]model.ClusterSummary{"clusters": {{ID: 3}}})
	srv.Reply(http.MethodGet, rulesPath, []model.AllowedIP{{ID: 57, ClusterID: 3, Address: "10.0.1.0/24"}})
	config := map[string]any{"cluster_id": 3, "cidr_block": "10.0.1.5/24"}
	r := ResourceAllowlistRule()

	state, diags := providertest.Apply(t, r, srv.Client(t), nil, config)
	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "57", state.ID)
	// The API finds a deleted rule again only by its network.
	posts := srv.CallsTo(http.MethodPost, rulesPath)
	require.Len(t, posts, 1)
	require.JSONEq(t, `{"ipAddress":"10.0.1.0/24"}`, string(posts[0].Body))

	state, diags = providertest.Read(t, r, srv.Client(t), state)
	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "10.0.1.0/24", state.Attributes["cidr_block"])

	diff, err := providertest.Plan(t, r, srv.Client(t), state, config)
	require.NoError(t, err)
	require.True(t, diff.Empty(), "the plan has a change: %#v", diff)
}

// cidr_block forces a new rule only when the network changes. The API stores
// the network of a block, in canonical form.
func TestPlanCIDRBlock(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, state, config string
		wantReplace         bool
	}{
		{name: "same block", state: "10.0.1.0/24", config: "10.0.1.0/24"},
		{name: "host bits in the same network", state: "10.0.1.0/24", config: "10.0.1.255/24"},
		{name: "IPv6 in other case", state: "2001:db8::/64", config: "2001:DB8::/64"},
		{name: "other network", state: "10.0.1.0/24", config: "10.0.2.0/24", wantReplace: true},
		{name: "other prefix length", state: "10.0.1.0/24", config: "10.0.1.0/25", wantReplace: true},
		{name: "other address", state: "192.0.2.20/32", config: "192.0.2.21/32", wantReplace: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			state := providertest.State("57", map[string]string{"cluster_id": "3", "cidr_block": tt.state, "rule_id": "57"})
			config := map[string]any{"cluster_id": 3, "cidr_block": tt.config}

			diff, err := providertest.Plan(t, ResourceAllowlistRule(), nil, state, config)

			require.NoError(t, err)
			if !tt.wantReplace {
				require.True(t, diff.Empty(), "the plan has a change: %#v", diff)
				return
			}
			require.True(t, diff.RequiresNew(), "the plan does not replace the rule")
		})
	}
}

// An imported rule starts from its ID alone, so Read must set every attribute.
func TestReadSetsEveryAttribute(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, "/account/1/clusters", map[string][]model.ClusterSummary{"clusters": {{ID: 2}, {ID: 3}}})
	srv.Reply(http.MethodGet, "/account/1/cluster/2/network/firewall/allowed", []model.AllowedIP{})
	srv.Reply(http.MethodGet, rulesPath, []model.AllowedIP{{ID: 57, ClusterID: 3, Address: "192.0.2.20/32"}})

	state, diags := providertest.Read(t, ResourceAllowlistRule(), srv.Client(t), providertest.State("57", nil))

	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "57", state.ID)
	require.Equal(t, "57", state.Attributes["rule_id"])
	require.Equal(t, "3", state.Attributes["cluster_id"])
	require.Equal(t, "192.0.2.20/32", state.Attributes["cidr_block"])
}

// A value that the schema does not accept must fail the read, so that the
// state does not keep an old value with no message.
func TestReadReportsStateSetError(t *testing.T) {
	// With TF_ACC set, ResourceData.Set panics on an error.
	t.Setenv("TF_ACC", "")
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, "/account/1/clusters", map[string][]model.ClusterSummary{"clusters": {{ID: 3}}})
	srv.Reply(http.MethodGet, rulesPath, []model.AllowedIP{{ID: 57, ClusterID: 3, Address: "192.0.2.20/32"}})
	r := ResourceAllowlistRule()
	r.Schema["cidr_block"].Type = schema.TypeList
	r.Schema["cidr_block"].Elem = &schema.Schema{Type: schema.TypeString}

	_, diags := providertest.Read(t, r, srv.Client(t), providertest.State("57", nil))

	require.True(t, diags.HasError(), "the read discarded the error of setting cidr_block")
	require.Equal(t, "The provider has an internal error", diags[0].Summary)
	require.Contains(t, diags[0].Detail, "cidr_block")
}

func TestDeleteRule(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		reply   scyllatest.Response
		wantErr string
	}{
		{name: "deleted", reply: scyllatest.Response{}},
		{name: "cluster already deleted", reply: scyllatest.Response{Error: "040001"}},
		{name: "API error", reply: scyllatest.Response{Error: "040901"}, wantErr: "API error 040901: General error deleting the firewall allowed ip"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Sequence(http.MethodDelete, rulePath, tt.reply)

			diags := providertest.Destroy(t, ResourceAllowlistRule(), srv.Client(t),
				providertest.State("57", map[string]string{"cluster_id": "3"}))

			require.Len(t, srv.CallsTo(http.MethodDelete, rulePath), 1)
			if tt.wantErr == "" {
				require.False(t, diags.HasError(), "%v", diags)
				return
			}
			require.Len(t, diags, 1)
			require.Equal(t, "Cannot delete allowlist rule 57 of cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
		})
	}
}

// The API answers 000002 for a rule that is not active in the cluster. The
// code also means "other account", so delete must read the rule list to know
// that the rule is gone.
func TestDeleteRuleGone(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		list    scyllatest.Response
		wantErr string
	}{
		{
			name: "the cluster does not list the rule",
			list: scyllatest.Response{Data: []model.AllowedIP{{ID: 56, ClusterID: 3, Address: "198.51.100.0/24"}}},
		},
		{
			name: "the cluster was deleted",
			list: scyllatest.Response{Error: "040001"},
		},
		{
			name:    "the cluster lists the rule",
			list:    scyllatest.Response{Data: []model.AllowedIP{{ID: 57, ClusterID: 3, Address: "192.0.2.20/32"}}},
			wantErr: "API error 000002: Forbidden\n\n",
		},
		{
			name:    "the list of rules fails",
			list:    scyllatest.Response{Error: "000000"},
			wantErr: "API error 000002: Forbidden, and the check for the rule in the cluster failed: API error 000000",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Error(http.MethodDelete, rulePath, "000002")
			srv.Sequence(http.MethodGet, rulesPath, tt.list)

			diags := providertest.Destroy(t, ResourceAllowlistRule(), srv.Client(t),
				providertest.State("57", map[string]string{"cluster_id": "3"}))

			require.Len(t, srv.CallsTo(http.MethodGet, rulesPath), 1)
			if tt.wantErr == "" {
				require.False(t, diags.HasError(), "%v", diags)
				return
			}
			require.Len(t, diags, 1)
			require.Equal(t, "Cannot delete allowlist rule 57 of cluster 3", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
		})
	}
}

// TestAllowlistRuleRead reads rule 9 from the clusters of the account. The
// rules of a cluster are read by its ID, also while the cluster has no
// datacenter. The read must not remove the rule from the state while a
// cluster the API could not read may have it.
func TestAllowlistRuleRead(t *testing.T) {
	t.Parallel()

	const (
		// The API omits dcCount for a cluster without a datacenter.
		cluster42 = `{"id":42,"status":"QUEUED"}`
		cluster43 = `{"id":43,"status":"ACTIVE","dcCount":1}`
		// unreadable is what the API sends for a cluster it could not read.
		unreadable = `{"error":{"code":"040023","message":"General Request Error","trace_id":"t1"}}`
	)

	tests := []struct {
		name     string
		clusters []string
		// ruleClusterID is the cluster that has the rule, 0 for none.
		ruleClusterID int
		// wantClusterID is the cluster of the rule read, 0 when the read
		// removes the rule from the state.
		wantClusterID int
		wantErr       string
	}{
		{
			name:          "a cluster has the rule",
			clusters:      []string{cluster43},
			ruleClusterID: 43,
			wantClusterID: 43,
		},
		{
			name:          "the API could not read another cluster",
			clusters:      []string{unreadable, cluster43},
			ruleClusterID: 43,
			wantClusterID: 43,
		},
		{
			// A filter of the clusters without a datacenter would remove
			// this rule from the state.
			name:          "a cluster without a datacenter has the rule",
			clusters:      []string{cluster43, cluster42},
			ruleClusterID: 42,
			wantClusterID: 42,
		},
		{
			name:     "no cluster has the rule",
			clusters: []string{cluster42, cluster43},
		},
		{
			name:     "a cluster the API could not read may have the rule",
			clusters: []string{unreadable, cluster43},
			wantErr:  "the API cannot read 1 of the clusters of the account, and they can have the rule\n\n" + diagerr.Retry,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method+" "+r.URL.Path == "GET /account/7/clusters" {
					_, _ = w.Write([]byte(`{"data":{"clusters":[` + strings.Join(tt.clusters, ",") + `]}}`))
					return
				}

				for _, id := range []int{42, 43} {
					if r.Method+" "+r.URL.Path != fmt.Sprintf("GET /account/7/cluster/%d/network/firewall/allowed", id) {
						continue
					}
					if id != tt.ruleClusterID {
						_, _ = w.Write([]byte(`{"data":[]}`))
						return
					}
					_, _ = fmt.Fprintf(w, `{"data":[{"id":9,"clusterId":%d,"address":"10.0.0.1/32"}]}`, id)
					return
				}

				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}))
			t.Cleanup(srv.Close)

			endpoint, err := url.Parse(srv.URL)
			require.NoError(t, err)

			client := &scylla.Client{
				Endpoint:   endpoint,
				Headers:    make(http.Header),
				HTTPClient: srv.Client(),
				Retry:      retrier.New(nil, nil),
				RetryOnce:  retrier.New(nil, nil),
				AccountID:  7,
			}

			d := ResourceAllowlistRule().TestResourceData()
			d.SetId("9")
			require.NoError(t, d.Set("cluster_id", 43))

			diags := resourceAllowlistRuleRead(t.Context(), d, client)

			if tt.wantErr != "" {
				require.True(t, diags.HasError())
				require.Equal(t, "Cannot find allowlist rule 9", diags[0].Summary)
				require.Equal(t, tt.wantErr, diags[0].Detail)
				require.Equal(t, "9", d.Id(), "the rule must stay in the state")
				require.Equal(t, 43, d.Get("cluster_id"), "the rule must keep its cluster_id")
				return
			}
			require.False(t, diags.HasError(), "%v", diags)

			if tt.wantClusterID == 0 {
				require.Empty(t, d.Id(), "the rule must be removed from the state")
				return
			}

			require.Equal(t, "9", d.Id())
			require.Equal(t, tt.wantClusterID, d.Get("cluster_id"))
			require.Equal(t, "10.0.0.1/32", d.Get("cidr_block"))
		})
	}
}
