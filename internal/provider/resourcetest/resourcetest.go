// Package resourcetest runs the plan and the apply of the SDK in unit tests.
package resourcetest

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"
)

// ApplyInPlace applies diff to state. diff must change the resource in place,
// and the apply must succeed. It returns the new state.
func ApplyInPlace(t testing.TB, r *schema.Resource, state *terraform.InstanceState, diff *terraform.InstanceDiff, meta any) *terraform.InstanceState {
	t.Helper()
	require.NotNil(t, diff, "the plan has no change")
	require.False(t, diff.RequiresNew(), "the plan replaces the resource")

	newState, diags := r.Apply(context.Background(), state, diff, meta)
	require.False(t, diags.HasError(), "%v", diags)
	return newState
}
