package stack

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

// TestUpdateStack drives the plan and the apply of the SDK. A change to
// attributes must update the stack in place and send the new attributes.
func TestUpdateStack(t *testing.T) {
	t.Parallel()

	srv := scyllatest.New(t)
	srv.Reply(http.MethodPost, "/", map[string]any{})
	c := srv.Client(t)
	c.Token = "stack-1:secret"

	r := ResourceStack()
	state := &terraform.InstanceState{ID: "stack-1", Attributes: map[string]string{
		"id":           "stack-1",
		"attributes.%": "1",
		"attributes.a": "old",
	}}
	config := terraform.NewResourceConfigRaw(map[string]any{"attributes": map[string]any{"a": "new"}})

	diff, err := r.Diff(context.Background(), state, config, c)
	require.NoError(t, err)
	newState := resourcetest.ApplyInPlace(t, r, state, diff, c)
	require.Equal(t, "new", newState.Attributes["attributes.a"])

	calls := srv.CallsTo(http.MethodPost, "/")
	require.Len(t, calls, 1)
	var sent model.Stack
	require.NoError(t, json.Unmarshal(calls[0].Body, &sent))
	require.Equal(t, "Update", sent.RequestType)
	require.Equal(t, map[string]any{"a": "new"}, sent.ResourceProperties)
}
