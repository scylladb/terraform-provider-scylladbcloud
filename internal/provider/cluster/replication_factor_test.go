package cluster

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/eapache/go-resiliency/retrier"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/stretchr/testify/require"
)

// existingClusterState is the state of a Standard cluster. A config with the
// same values plans no replacement. When the SDK plans a replacement, it runs
// CustomizeDiff again without state, which hides what the state does. rf is
// empty for state written before replication_factor existed.
func existingClusterState(rf, minNodes string) *terraform.InstanceState {
	attrs := map[string]string{
		"id":                            "42",
		"name":                          "cluster",
		"cloud":                         "AWS",
		"region":                        "us-east-1",
		"node_type":                     "i3.large",
		"node_disk_size":                "468",
		"min_nodes":                     minNodes,
		"user_api_interface":            "CQL",
		"enable_dns":                    "true",
		"enable_vpc_peering":            "true",
		"backup_retention_days":         "1",
		"cidr_block":                    "172.31.0.0/16",
		"scylla_version":                "2025.1",
		"availability_zone_ids.#":       "0",
		"encryption_at_rest.#":          "1",
		"encryption_at_rest.0.enabled":  "true",
		"encryption_at_rest.0.key_id":   "key-deadbeef",
		"encryption_at_rest.0.provider": "scylla-aws",
	}
	if rf != "" {
		attrs["replication_factor"] = rf
	}
	return &terraform.InstanceState{ID: "42", Attributes: attrs}
}

// TestReplicationFactorPlan drives the real diff path, including CustomizeDiff.
func TestReplicationFactorPlan(t *testing.T) {
	t.Parallel()

	config := func(rf cty.Value) map[string]cty.Value {
		return map[string]cty.Value{
			"name":               cty.StringVal("cluster"),
			"cloud":              cty.StringVal("AWS"),
			"region":             cty.StringVal("us-east-1"),
			"node_type":          cty.StringVal("i3.large"),
			"min_nodes":          cty.NumberIntVal(6),
			"replication_factor": rf,
		}
	}

	existing := func(rf string) *terraform.InstanceState {
		return existingClusterState(rf, "6")
	}

	// change returns the replication_factor diff, or nil if the plan does not
	// change it. The SDK also lists attributes whose old and new values match.
	change := func(diff *terraform.InstanceDiff) *terraform.ResourceAttrDiff {
		if diff == nil {
			return nil
		}
		attr := diff.Attributes["replication_factor"]
		if attr == nil || (!attr.NewComputed && attr.Old == attr.New) {
			return nil
		}
		return attr
	}

	t.Run("new cluster without a value plans it as known after apply", func(t *testing.T) {
		t.Parallel()

		diff, err := clusterDiff(t, nil, config(cty.NullVal(cty.Number)))
		require.NoError(t, err)

		attr := diff.Attributes["replication_factor"]
		require.NotNil(t, attr)
		require.True(t, attr.NewComputed)
	})

	t.Run("new cluster with a value plans that value", func(t *testing.T) {
		t.Parallel()

		diff, err := clusterDiff(t, nil, config(cty.NumberIntVal(2)))
		require.NoError(t, err)

		attr := diff.Attributes["replication_factor"]
		require.NotNil(t, attr)
		require.Equal(t, "2", attr.New)
	})

	t.Run("the base state plans no replacement", func(t *testing.T) {
		t.Parallel()

		// The other subtests depend on this. Without it, a replacement
		// planned for another attribute hides what replication_factor does.
		diff, err := clusterDiff(t, existing("3"), config(cty.NullVal(cty.Number)))
		require.NoError(t, err)
		require.False(t, diff != nil && diff.RequiresNew())
	})

	t.Run("no value in config keeps the value in state", func(t *testing.T) {
		t.Parallel()

		diff, err := clusterDiff(t, existing("2"), config(cty.NullVal(cty.Number)))
		require.NoError(t, err)
		require.Nil(t, change(diff))
	})

	t.Run("same value is no change", func(t *testing.T) {
		t.Parallel()

		diff, err := clusterDiff(t, existing("3"), config(cty.NumberIntVal(3)))
		require.NoError(t, err)
		require.Nil(t, change(diff))
	})

	t.Run("a change replaces the cluster", func(t *testing.T) {
		t.Parallel()

		diff, err := clusterDiff(t, existing("3"), config(cty.NumberIntVal(2)))
		require.NoError(t, err)

		attr := change(diff)
		require.NotNil(t, attr)
		require.Equal(t, "3", attr.Old)
		require.Equal(t, "2", attr.New)
		require.True(t, attr.RequiresNew, "the API can set the replication factor only at creation")
	})

	t.Run("a value against state without one does not replace the cluster", func(t *testing.T) {
		t.Parallel()

		// Old state does not tell the real value. Replacing here could
		// destroy a cluster that already has the configured value.
		diff, err := clusterDiff(t, existing(""), config(cty.NumberIntVal(3)))
		require.NoError(t, err)
		require.Nil(t, change(diff))
		require.False(t, diff != nil && diff.RequiresNew())
	})
}

func TestReplicationFactorUnknownWarning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		stateRF  string
		configRF cty.Value
		wantWarn bool
	}{
		{name: "value in config against state without one", configRF: cty.NumberIntVal(2), wantWarn: true},
		{name: "no value in config against state without one", configRF: cty.NullVal(cty.Number)},
		{name: "value in config against state with one", stateRF: "3", configRF: cty.NumberIntVal(2)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			state := existingClusterState(tt.stateRF, "6")
			state.RawConfig = clusterRawConfig(map[string]cty.Value{
				"name":               cty.StringVal("cluster"),
				"cloud":              cty.StringVal("AWS"),
				"region":             cty.StringVal("us-east-1"),
				"node_type":          cty.StringVal("i3.large"),
				"min_nodes":          cty.NumberIntVal(6),
				"replication_factor": tt.configRF,
			})

			diags := replicationFactorUnknownWarning(ResourceCluster().Data(state))
			if !tt.wantWarn {
				require.Empty(t, diags)
				return
			}
			require.Len(t, diags, 1)
			require.Equal(t, diag.Warning, diags[0].Severity)
			require.Equal(t, "Replication factor of cluster 42 was not checked", diags[0].Summary)
		})
	}
}

func TestSetClusterKVsSetsReplicationFactor(t *testing.T) {
	t.Parallel()

	cluster := func(rf int64) *model.Cluster {
		return &model.Cluster{
			ID:                123,
			ClusterName:       "cluster",
			UserAPIInterface:  "CQL",
			Status:            "ACTIVE",
			Region:            &model.CloudProviderRegion{ExternalID: "us-east-1"},
			ScyllaVersion:     &model.ScyllaVersion{Version: "2025.1"},
			Datacenter:        &model.Datacenter{Name: "AWS_US_EAST_1"},
			Datacenters:       []model.Datacenter{{}},
			ReplicationFactor: rf,
		}
	}

	t.Run("reads the value from the API", func(t *testing.T) {
		t.Parallel()

		data := ResourceCluster().TestResourceData()
		require.NoError(t, setClusterKVs(data, cluster(2), "AWS", nil, "", nil, &scylla.CloudProvider{}))
		require.Equal(t, 2, data.Get("replication_factor"))
	})

	t.Run("keeps the state when the API reports no value", func(t *testing.T) {
		t.Parallel()

		data := ResourceCluster().TestResourceData()
		require.NoError(t, data.Set("replication_factor", 2))
		require.NoError(t, setClusterKVs(data, cluster(0), "AWS", nil, "", nil, &scylla.CloudProvider{}))
		require.Equal(t, 2, data.Get("replication_factor"))
	})
}

func TestValidateMinNodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		minNodes          int
		replicationFactor int
		wantErr           string
	}{
		{name: "one node per rack", minNodes: 3, replicationFactor: 3},
		{name: "two nodes per rack", minNodes: 4, replicationFactor: 2},
		{name: "one rack", minNodes: 3, replicationFactor: 1},
		{name: "more racks than the smallest cluster", minNodes: 5, replicationFactor: 5},
		{name: "not a multiple", minNodes: 3, replicationFactor: 2, wantErr: "min_nodes must be a multiple of replication_factor (2), got 3"},
		{name: "fewer nodes than racks", minNodes: 3, replicationFactor: 5, wantErr: "min_nodes must be a multiple of replication_factor (5), got 3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validateMinNodes(tt.minNodes, tt.replicationFactor)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

// TestMinNodesPlan checks which replication factor the plan uses to check
// min_nodes.
func TestMinNodesPlan(t *testing.T) {
	t.Parallel()

	config := func(minNodes int64, rf cty.Value) map[string]cty.Value {
		return map[string]cty.Value{
			"name":               cty.StringVal("cluster"),
			"cloud":              cty.StringVal("AWS"),
			"region":             cty.StringVal("us-east-1"),
			"node_type":          cty.StringVal("i3.large"),
			"min_nodes":          cty.NumberIntVal(minNodes),
			"replication_factor": rf,
		}
	}

	tests := []struct {
		name    string
		state   *terraform.InstanceState
		config  map[string]cty.Value
		wantErr string
	}{
		{
			name:    "new cluster without a value uses the default",
			config:  config(4, cty.NullVal(cty.Number)),
			wantErr: "min_nodes must be a multiple of replication_factor (3), got 4",
		},
		{
			name:   "new cluster uses the configured value",
			config: config(4, cty.NumberIntVal(2)),
		},
		{
			name:    "new cluster with a configured value rejects a value that is not a multiple",
			config:  config(5, cty.NumberIntVal(2)),
			wantErr: "min_nodes must be a multiple of replication_factor (2), got 5",
		},
		{
			name:   "unknown value is not checked",
			config: config(5, cty.UnknownVal(cty.Number)),
		},
		{
			name:   "existing cluster without a value in config uses the state",
			state:  existingClusterState("2", "4"),
			config: config(8, cty.NullVal(cty.Number)),
		},
		{
			name:    "existing cluster rejects a scale to a value that is not a multiple",
			state:   existingClusterState("2", "4"),
			config:  config(5, cty.NullVal(cty.Number)),
			wantErr: "min_nodes must be a multiple of replication_factor (2), got 5",
		},
		{
			// The real value is not known until the next refresh.
			name:   "state from older versions is not checked",
			state:  existingClusterState("", "6"),
			config: config(4, cty.NullVal(cty.Number)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := clusterDiff(t, tt.state, tt.config)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

// TestValidateAvailabilityZoneIDs checks the zones at creation. The plan
// limits the count to the replication factor, so creation must accept more
// than three zones.
func TestValidateAvailabilityZoneIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		azIDs   []string
		wantErr string
	}{
		{name: "one zone", azIDs: []string{"use1-az1"}},
		{name: "four zones", azIDs: []string{"use1-az1", "use1-az2", "use1-az4", "use1-az5"}},
		{name: "six zones", azIDs: []string{"use1-az1", "use1-az2", "use1-az3", "use1-az4", "use1-az5", "use1-az6"}},
		{name: "no zones", wantErr: "at least 1 availability zone ID is required"},
		{name: "duplicate zones", azIDs: []string{"use1-az1", "use1-az1"}, wantErr: "duplicate availability zone IDs are not allowed: [use1-az1]"},
		{name: "zone not in the region", azIDs: []string{"use1-az1", "usw2-az1"}, wantErr: "usw2-az1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/account/7/cloud-account/5/region/1/zones", r.URL.Path)
				_, _ = w.Write([]byte(`{"data":[` +
					`{"id":"use1-az1"},{"id":"use1-az2"},{"id":"use1-az3"},` +
					`{"id":"use1-az4"},{"id":"use1-az5"},{"id":"use1-az6"}]}`))
			}))
			defer srv.Close()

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

			err = validateAvailabilityZoneIDs(context.Background(), client, 5, 1, tt.azIDs)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// TestAvailabilityZonesPlan checks the number of zones against the replication
// factor that the plan uses.
func TestAvailabilityZonesPlan(t *testing.T) {
	t.Parallel()

	zones := func(ids ...string) cty.Value {
		values := make([]cty.Value, 0, len(ids))
		for _, id := range ids {
			values = append(values, cty.StringVal(id))
		}
		return cty.SetVal(values)
	}

	config := func(azIDs, rf cty.Value) map[string]cty.Value {
		return map[string]cty.Value{
			"name":                  cty.StringVal("cluster"),
			"cloud":                 cty.StringVal("AWS"),
			"region":                cty.StringVal("us-east-1"),
			"node_type":             cty.StringVal("i3.large"),
			"min_nodes":             cty.NumberIntVal(12),
			"availability_zone_ids": azIDs,
			"replication_factor":    rf,
		}
	}

	const tooManyZones = "availability_zone_ids must have at most replication_factor (2) zones, got 3; " +
		"ScyllaDB Cloud puts no rack in the additional zones"

	tests := []struct {
		name    string
		state   *terraform.InstanceState
		config  map[string]cty.Value
		wantErr string
	}{
		{
			name:    "more zones than racks",
			config:  config(zones("use1-az1", "use1-az2", "use1-az4"), cty.NumberIntVal(2)),
			wantErr: tooManyZones,
		},
		{
			name:   "one zone for each rack",
			config: config(zones("use1-az1", "use1-az2"), cty.NumberIntVal(2)),
		},
		{
			name:   "fewer zones than racks",
			config: config(zones("use1-az1", "use1-az2"), cty.NumberIntVal(6)),
		},
		{
			name:   "more than three zones for more than three racks",
			config: config(zones("use1-az1", "use1-az2", "use1-az4", "use1-az5"), cty.NumberIntVal(4)),
		},
		{
			name:   "more zones than racks above three",
			config: config(zones("use1-az1", "use1-az2", "use1-az3", "use1-az4", "use1-az5"), cty.NumberIntVal(4)),
			wantErr: "availability_zone_ids must have at most replication_factor (4) zones, got 5; " +
				"ScyllaDB Cloud puts no rack in the additional zones",
		},
		{
			name:   "new cluster without a value uses the default",
			config: config(zones("use1-az1", "use1-az2", "use1-az4"), cty.NullVal(cty.Number)),
		},
		{
			name:   "unknown zones are not checked",
			config: config(cty.UnknownVal(cty.Set(cty.String)), cty.NumberIntVal(2)),
		},
		{
			name:   "unknown value is not checked",
			config: config(zones("use1-az1", "use1-az2", "use1-az4"), cty.UnknownVal(cty.Number)),
		},
		{
			name:    "existing cluster without a value in config uses the state",
			state:   existingClusterState("2", "6"),
			config:  config(zones("use1-az1", "use1-az2", "use1-az4"), cty.NullVal(cty.Number)),
			wantErr: tooManyZones,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := clusterDiff(t, tt.state, tt.config)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}
