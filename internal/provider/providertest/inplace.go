package providertest

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

// BrokenFields are the fields whose change plans an Update that cannot work.
// CheckInPlaceFields expects their check to fail until BrokenFieldsTicket is
// done. When a fix makes a field ForceNew or sends it in Update, remove the
// field from this list.
var BrokenFields = map[string][]string{
	"scylladbcloud_allowlist_rule":     {"cluster_id"},
	"scylladbcloud_vpc_peering":        {"allow_cql"},
	"scylladbcloud_cluster_connection": {"cluster_id", "data"},
	"scylladbcloud_serverless_cluster": {"cluster_id", "enable_dns"},
}

// BrokenFieldsTicket is the ticket that fixes BrokenFields.
const BrokenFieldsTicket = "CLOUD-5782"

// UpdatableFields returns the paths of the fields that the user can set and
// that a change does not replace. A field in a block has the path
// "block.field". For a block, it returns the fields in the block, or the block
// itself if it has none. ForceNew on a block applies to all its fields.
//
// A block that has fields of its own is not a path, so CheckInPlaceFields
// does not add or remove the whole block.
func UpdatableFields(fields map[string]*schema.Schema, prefix string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		s := fields[name]
		settable := s.Optional || s.Required
		switch r, isBlock := s.Elem.(*schema.Resource); {
		case s.ForceNew:
		case isBlock:
			inner := UpdatableFields(r.Schema, prefix+name+".")
			if len(inner) == 0 && settable {
				inner = []string{prefix + name}
			}
			out = append(out, inner...)
		case settable:
			out = append(out, prefix+name)
		}
	}
	return out
}

// Fixture is one resource in a fake API.
type Fixture struct {
	Name string
	// State returns the state of the resource.
	State func() *terraform.InstanceState
	// Config is the config of the same resource. CheckInPlaceFields checks
	// the fields that Config sets.
	Config map[string]cty.Value
	// Serve starts a fake API that has the resource and returns the meta
	// of the provider for it.
	Serve func(t testing.TB) (meta any, srv *scyllatest.Server)
	// Values has two new values for a field. Give them when the values that
	// CheckInPlaceFields makes are not valid. Value 1 must not be the old
	// value. Value 2 must not be value 1. Make value 2 the old value only
	// for a field that has two values, such as a bool.
	Values map[string][2]cty.Value
	// DeleteOnly are the fields that only Delete sends to the API, such as a
	// backup setting. For these fields, a change to the Delete request is
	// sufficient. For all other fields, the Update requests must change.
	DeleteOnly []string
}

// CheckInPlaceFields checks review rule 3 of CONTRIBUTING.md for the resource
// name: a change to a field that the user can set replaces the resource or
// reaches the API.
//
// For each field of UpdatableFields that a fixture sets, it does two runs,
// each on a new fake API. Run 1 changes the field from the old value to value
// 1. Run 2 changes it from the old value to value 2. When value 2 is the old
// value, as for a bool, run 2 changes the field to value 1 and then to value
// 2, and it stops if the change to value 1 replaces the resource. Each run
// applies each change and then deletes the resource.
//
// The last change of both runs must replace the resource, or the last Update
// of the two runs must send different requests. For a field in
// Fixture.DeleteOnly, different Delete requests are also sufficient. For a
// field in BrokenFields, this check must fail. A failure of the fixture or of
// the plan always fails t. Each field must be set by a fixture.
//
// TestFieldsReplaceOrUpdate requires a call in a test function of each
// resource. That function must not skip.
func CheckInPlaceFields(t *testing.T, name string, r *schema.Resource, fixtures ...Fixture) {
	t.Helper()

	fields := UpdatableFields(r.Schema, "")
	checked := map[string]bool{}
	valued := map[string]bool{}
	for _, fx := range fixtures {
		for field := range fx.Values {
			valued[field] = true
		}
		for _, field := range fx.DeleteOnly {
			valued[field] = true
		}
		for _, field := range fields {
			old, ok := lookup(t, fx.Config, field)
			if !ok {
				continue
			}
			checked[field] = true
			t.Run(fx.Name+"/"+field, func(t *testing.T) {
				t.Parallel()
				problem := checkField(t, r, fx, field, old)
				if !slices.Contains(BrokenFields[name], field) {
					if problem != "" {
						t.Error(problem)
					}
					return
				}
				xfail.Run(t, BrokenFieldsTicket, func(x *xfail.T) {
					if problem != "" {
						x.Error(problem)
					}
				})
			})
		}
	}
	for _, field := range fields {
		if !checked[field] {
			t.Errorf("no fixture sets %q. Set it in the Config of a fixture", field)
		}
	}
	for _, field := range slices.Sorted(maps.Keys(valued)) {
		if !checked[field] {
			t.Errorf("a fixture names %q in Values or DeleteOnly, but no fixture checks this field. Remove it", field)
		}
	}
}

// checkField returns why a change to field does not replace the resource and
// does not reach the API, or "" when it does one of them.
func checkField(t *testing.T, r *schema.Resource, fx Fixture, field string, old cty.Value) string {
	t.Helper()
	values, ok := fx.Values[field]
	if !ok {
		values = [2]cty.Value{next(t, field, old, 1), next(t, field, old, 2)}
	}
	if values[0].RawEquals(old) || values[1].RawEquals(values[0]) {
		t.Fatalf("the values of %q are %#v and %#v. Value 1 must not be the old value "+
			"and value 2 must not be value 1", field, values[0], values[1])
	}
	steps := [2][]cty.Value{{values[0]}, {values[1]}}
	if values[1].RawEquals(old) {
		steps[1] = values[:]
	}

	var runs [2]run
	t.Run("apply", func(t *testing.T) {
		for i := range runs {
			t.Run(strconv.Itoa(i+1), func(t *testing.T) {
				t.Parallel()
				runs[i] = apply(t, r, fx, field, steps[i])
			})
		}
	})
	if t.Failed() {
		t.FailNow()
	}

	for _, run := range runs {
		if run.problem != "" {
			return run.problem
		}
	}
	deleteOnly := slices.Contains(fx.DeleteOnly, field)
	switch {
	case runs[0].replaced && runs[1].replaced:
		return ""
	case runs[0].replaced || runs[1].replaced:
		return fmt.Sprintf("a change to %q replaces the resource for one value only", field)
	case !slices.Equal(runs[0].update, runs[1].update):
		return ""
	case deleteOnly && !slices.Equal(runs[0].delete, runs[1].delete):
		return ""
	case deleteOnly:
		return fmt.Sprintf("a change to %q does not reach the API. Update and Delete send the same requests "+
			"for %#v and for %#v:\n%s", field, values[0], values[1], strings.Join(append(runs[0].update, runs[0].delete...), "\n"))
	}
	return fmt.Sprintf("a change to %q does not reach the API. Update sends the same requests "+
		"for %#v and for %#v:\n%s", field, values[0], values[1], strings.Join(runs[0].update, "\n"))
}

type run struct {
	replaced bool
	// update and delete are the requests other than GET of the last change
	// and of the delete.
	update, delete []string
	// problem is the error of an apply.
	problem string
}

// apply changes field to each value in turn, applies each change and deletes
// the resource. It stops at a change that replaces the resource.
func apply(t *testing.T, r *schema.Resource, fx Fixture, field string, values []cty.Value) run {
	meta, srv := fx.Serve(t)
	state := fx.State()
	start := 0
	for _, v := range values {
		start = len(srv.Calls())
		diff, err := plan(r, state, set(t, fx.Config, field, v), meta)
		require.NoError(t, err)
		require.NotNil(t, diff, "a change of %q to %#v plans no change", field, v)
		if diff.RequiresNew() {
			return run{replaced: true}
		}
		var diags diag.Diagnostics
		state, diags = r.Apply(context.Background(), state, diff, meta)
		if diags.HasError() {
			return run{problem: fmt.Sprintf("the update of %q to %#v fails: %v", field, v, diags)}
		}
	}
	res := run{update: writes(srv.Calls()[start:])}

	start = len(srv.Calls())
	if _, diags := r.Apply(context.Background(), state, &terraform.InstanceDiff{Destroy: true}, meta); diags.HasError() {
		return run{problem: fmt.Sprintf("the delete after a change to %q fails: %v", field, diags)}
	}
	res.delete = writes(srv.Calls()[start:])
	return res
}

// writes returns the calls other than GET as text.
func writes(calls []scyllatest.Call) []string {
	var out []string
	for _, c := range calls {
		if c.Method != http.MethodGet {
			out = append(out, fmt.Sprintf("%s %s?%s %s", c.Method, c.Path, c.Query, c.Body))
		}
	}
	return out
}

// plan validates config and plans it against a copy of state, as
// PlanResourceChange does. Attributes that are not in config are null. The
// diff has the raw config, as Terraform gives it to Apply.
func plan(r *schema.Resource, state *terraform.InstanceState, config map[string]cty.Value, meta any) (*terraform.InstanceDiff, error) {
	block := r.CoreConfigSchema()
	attrs := map[string]cty.Value{}
	for name, ty := range block.ImpliedType().AttributeTypes() {
		if v, ok := config[name]; ok {
			attrs[name] = v
		} else {
			attrs[name] = cty.NullVal(ty)
		}
	}
	value := cty.ObjectVal(attrs)
	rc := terraform.NewResourceConfigShimmed(value, block)
	if diags := r.Validate(rc); diags.HasError() {
		return nil, fmt.Errorf("config is not valid: %v", diags)
	}

	planState := state.DeepCopy()
	planState.RawConfig = value
	diff, err := r.Diff(context.Background(), planState, rc, meta)
	if diff != nil {
		diff.RawConfig = value
	}
	return diff, err
}

// lookup returns the value of the field at path in config. ok is false when
// the value is null.
func lookup(t testing.TB, config map[string]cty.Value, path string) (cty.Value, bool) {
	t.Helper()
	parts := strings.Split(path, ".")
	v, ok := config[parts[0]]
	for _, p := range parts[1:] {
		if !ok || v.IsNull() {
			return v, false
		}
		v = onlyObject(t, path, v).GetAttr(p)
	}
	return v, ok && !v.IsNull()
}

// set returns a copy of config with the field at path set to v.
func set(t testing.TB, config map[string]cty.Value, path string, v cty.Value) map[string]cty.Value {
	t.Helper()
	parts := strings.Split(path, ".")
	out := maps.Clone(config)
	out[parts[0]] = setIn(t, path, out[parts[0]], parts[1:], v)
	return out
}

func setIn(t testing.TB, path string, in cty.Value, parts []string, v cty.Value) cty.Value {
	if len(parts) == 0 {
		return v
	}
	attrs := onlyObject(t, path, in).AsValueMap()
	attrs[parts[0]] = setIn(t, path, attrs[parts[0]], parts[1:], v)
	obj := cty.ObjectVal(attrs)
	switch {
	case in.Type().IsListType():
		return cty.ListVal([]cty.Value{obj})
	case in.Type().IsSetType():
		return cty.SetVal([]cty.Value{obj})
	}
	return obj
}

// onlyObject returns v, or the only element of v if v is a block.
func onlyObject(t testing.TB, path string, v cty.Value) cty.Value {
	t.Helper()
	if !v.Type().IsListType() && !v.Type().IsSetType() {
		return v
	}
	if v.LengthInt() != 1 {
		t.Fatalf("the config of a fixture must have one %s block, not %d", path, v.LengthInt())
	}
	return v.AsValueSlice()[0]
}

// next returns new value n of a field: a changed string or number, the
// inverted bool or the old bool, or a list, set or map with one more element.
func next(t testing.TB, field string, v cty.Value, n int) cty.Value {
	t.Helper()
	ty := v.Type()
	switch {
	case ty == cty.String:
		return cty.StringVal(v.AsString() + "-" + strconv.Itoa(n))
	case ty == cty.Number:
		step := big.NewFloat(float64(n))
		if !v.AsBigFloat().IsInt() {
			step.Quo(step, big.NewFloat(100))
		}
		return cty.NumberVal(new(big.Float).Add(v.AsBigFloat(), step))
	case ty == cty.Bool:
		if n == 1 {
			return v.Not()
		}
		return v
	case (ty.IsListType() || ty.IsSetType()) && v.LengthInt() > 0 && ty.ElementType().IsPrimitiveType():
		elems := v.AsValueSlice()
		elems = append(elems, next(t, field, elems[len(elems)-1], n))
		if ty.IsListType() {
			return cty.ListVal(elems)
		}
		return cty.SetVal(elems)
	case ty.IsMapType() && ty.ElementType() == cty.String:
		m := map[string]cty.Value{}
		if v.LengthInt() > 0 {
			m = v.AsValueMap()
		}
		m["providertest"] = cty.StringVal(strconv.Itoa(n))
		return cty.MapVal(m)
	}
	t.Fatalf("no new value for %q of type %s. Give two values in Fixture.Values", field, ty.FriendlyName())
	return cty.NilVal
}
