// Package providertest runs the create, read, update and delete functions of
// a resource the way Terraform does, without a Terraform binary. Use it with
// scyllatest, which stands in for the API.
package providertest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	ctyjson "github.com/hashicorp/go-cty/cty/json"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// State returns the state of a resource with id and attrs, which use the
// flatmap keys of the SDK, such as "scaling.#".
func State(id string, attrs map[string]string) *terraform.InstanceState {
	a := map[string]string{"id": id}
	for k, v := range attrs {
		a[k] = v
	}
	return &terraform.InstanceState{ID: id, Attributes: a}
}

// Apply plans config against state and applies the plan: a create when state
// is nil, else an update. It fails the test when the plan has no change or
// replaces the resource.
func Apply(t testing.TB, r *schema.Resource, meta any, state *terraform.InstanceState, config map[string]any) (*terraform.InstanceState, diag.Diagnostics) {
	t.Helper()
	diff, err := Plan(t, r, meta, state, config)
	if err != nil {
		t.Fatalf("providertest: plan: %v", err)
	}
	if diff == nil || diff.Empty() {
		t.Fatal("providertest: the plan has no change")
	}
	if state != nil && diff.RequiresNew() {
		t.Fatal("providertest: the plan replaces the resource")
	}
	return r.Apply(context.Background(), state, diff, meta)
}

// Plan plans config against state, as PlanResourceChange does. The diff has
// the raw config, as Terraform gives it to Apply.
func Plan(t testing.TB, r *schema.Resource, meta any, state *terraform.InstanceState, config map[string]any) (*terraform.InstanceDiff, error) {
	t.Helper()
	return PlanRaw(t, r, meta, state, RawConfig(t, r, config))
}

// PlanRaw is Plan for a raw config, for example one with unknown values.
func PlanRaw(t testing.TB, r *schema.Resource, meta any, state *terraform.InstanceState, raw cty.Value) (*terraform.InstanceDiff, error) {
	t.Helper()
	// PlanResourceChange gives CustomizeDiff the raw config through the
	// state, so the plan state must have it too.
	planState := &terraform.InstanceState{}
	if state != nil {
		planState = state.DeepCopy()
	}
	planState.RawConfig = raw

	diff, err := r.Diff(context.Background(), planState, terraform.NewResourceConfigShimmed(raw, r.CoreConfigSchema()), meta)
	if diff != nil {
		diff.RawConfig = raw
	}
	return diff, err
}

// Read refreshes state. A nil state in the result means that the resource
// is gone.
func Read(t testing.TB, r *schema.Resource, meta any, state *terraform.InstanceState) (*terraform.InstanceState, diag.Diagnostics) {
	t.Helper()
	return r.RefreshWithoutUpgrade(context.Background(), state, meta)
}

// Destroy deletes the resource in state.
func Destroy(t testing.TB, r *schema.Resource, meta any, state *terraform.InstanceState) diag.Diagnostics {
	t.Helper()
	_, diags := r.Apply(context.Background(), state, &terraform.InstanceDiff{Destroy: true}, meta)
	return diags
}

// RawConfig converts config to the value that ResourceData.GetRawConfig
// returns. Attributes and blocks that config does not set are null. Terraform
// sends an empty list or set for a block that is not set, so code that reads
// the raw value of a block needs the block in config.
func RawConfig(t testing.TB, r *schema.Resource, config map[string]any) cty.Value {
	t.Helper()
	b, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("providertest: encode the config: %v", err)
	}
	v, err := ctyjson.Unmarshal(b, r.CoreConfigSchema().ImpliedType())
	if err != nil {
		t.Fatalf("providertest: convert the config: %v", err)
	}
	return v
}
