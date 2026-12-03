package connection

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/resourcetest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

// TestUpdateConnection drives the plan and the apply of the SDK. A change to
// name, cidrlist and status must update the connection in place and send the
// new values. The wait for the status takes 5 seconds, the delay of
// waitForClusterConnection.
func TestUpdateConnection(t *testing.T) {
	t.Parallel()

	const path = "/account/1/cluster/7/network/vpc/connection/9"
	srv := scyllatest.New(t)
	srv.Reply(http.MethodPatch, path, nil)
	srv.Reply(http.MethodGet, path, model.ClusterConnection{ID: 9, Status: "INACTIVE", ExternalID: "tgw-attach-1"})
	c := srv.Client(t)

	r := ResourceClusterConnection()
	state := &terraform.InstanceState{ID: "9", Attributes: map[string]string{
		"id":          "9",
		"name":        "old",
		"cluster_id":  "7",
		"datacenter":  "AWS_US_EAST_1",
		"cidrlist.#":  "1",
		"cidrlist.0":  "10.0.0.0/16",
		"type":        "AWS_TGW_ATTACHMENT",
		"status":      "ACTIVE",
		"external_id": "tgw-attach-1",
		"data.%":      "1",
		"data.tgwid":  "tgw-1",
	}}
	config := terraform.NewResourceConfigRaw(map[string]any{
		"name":       "new",
		"cluster_id": 7,
		"datacenter": "AWS_US_EAST_1",
		"cidrlist":   []any{"10.0.0.0/16", "10.1.0.0/16"},
		"type":       "AWS_TGW_ATTACHMENT",
		"status":     "INACTIVE",
		"data":       map[string]any{"tgwid": "tgw-1"},
	})

	diff, err := r.Diff(context.Background(), state, config, c)
	require.NoError(t, err)
	resourcetest.ApplyInPlace(t, r, state, diff, c)

	calls := srv.CallsTo(http.MethodPatch, path)
	require.Len(t, calls, 1)
	var sent model.ClusterConnectionUpdateRequest
	require.NoError(t, json.Unmarshal(calls[0].Body, &sent))
	require.Equal(t, model.ClusterConnectionUpdateRequest{
		Name:     "new",
		CIDRList: []string{"10.0.0.0/16", "10.1.0.0/16"},
		Status:   "INACTIVE",
	}, sent)
}
