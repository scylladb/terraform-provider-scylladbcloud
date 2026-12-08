package providertest

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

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
	// Config is the config of the resource, in the form that Apply takes.
	// CheckInPlaceFields checks the fields that Config sets.
	Config map[string]any
	// Start starts a fake API that has the resource. It returns the meta of
	// the provider, the server and the state of the resource.
	Start func(t *testing.T) (meta any, srv *scyllatest.Server, state *terraform.InstanceState)
	// Values has two new values for a field. Give them when the values that
	// CheckInPlaceFields makes are not valid. Value 1 must not be the old
	// value. Value 2 must not be value 1. Make value 2 the old value only
	// for a field that has two values, such as a bool.
	Values map[string][2]any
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
// applies each change. For a field in Fixture.DeleteOnly, it then deletes the
// resource.
//
// The last change of both runs must replace the resource, or the last Update
// of each run must send a request, and the two requests must be different.
// For a field in Fixture.DeleteOnly, the two Delete requests must be
// different. For a field in BrokenFields, this check must fail. A failure of
// the fixture or of the plan always fails t. The Config of a fixture must
// match its state. Each field must be set by a fixture.
//
// TestFieldsReplaceOrUpdate requires a call of it for each resource.
func CheckInPlaceFields(t *testing.T, name string, r *schema.Resource, fixtures ...Fixture) {
	t.Helper()

	fields := UpdatableFields(r.Schema, "")
	checked := map[string]bool{}
	for _, fx := range fixtures {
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
}

// checkField returns why a change to field does not replace the resource and
// does not reach the API, or "" when it does one of them.
func checkField(t *testing.T, r *schema.Resource, fx Fixture, field string, old any) string {
	t.Helper()
	values, ok := fx.Values[field]
	if !ok {
		values = [2]any{next(t, field, old, 1), next(t, field, old, 2)}
	}
	if reflect.DeepEqual(values[0], old) || reflect.DeepEqual(values[1], values[0]) {
		t.Fatalf("the values of %q are %#v and %#v. Value 1 must not be the old value "+
			"and value 2 must not be value 1", field, values[0], values[1])
	}
	steps := [2][]any{{values[0]}, {values[1]}}
	if reflect.DeepEqual(values[1], old) {
		steps[1] = values[:]
	}

	deleteOnly := slices.Contains(fx.DeleteOnly, field)
	runs := [2]run{apply(t, r, fx, field, steps[0], deleteOnly), apply(t, r, fx, field, steps[1], deleteOnly)}
	for _, run := range runs {
		if run.problem != "" {
			return run.problem
		}
	}
	switch {
	case runs[0].replaced && runs[1].replaced:
		return ""
	case runs[0].replaced || runs[1].replaced:
		return fmt.Sprintf("a change to %q replaces the resource for one value only", field)
	case deleteOnly && !slices.Equal(runs[0].delete, runs[1].delete):
		return ""
	case deleteOnly:
		return fmt.Sprintf("a change to %q does not reach the API. Delete sends the same requests "+
			"for %#v and for %#v:\n%s", field, values[0], values[1], strings.Join(runs[0].delete, "\n"))
	case len(runs[0].update) == 0 || len(runs[1].update) == 0:
		// Both directions of a bool must reach the API.
		return fmt.Sprintf("a change to %q sends no request in Update for %#v or for %#v", field, values[0], values[1])
	case !slices.Equal(runs[0].update, runs[1].update):
		return ""
	}
	return fmt.Sprintf("a change to %q does not reach the API. Update sends the same requests "+
		"for %#v and for %#v:\n%s", field, values[0], values[1], strings.Join(runs[0].update, "\n"))
}

type run struct {
	replaced bool
	// update are the requests other than GET of the last change. delete are
	// those of the delete, for a field in Fixture.DeleteOnly only.
	update, delete []string
	// problem is the error of an apply.
	problem string
}

// apply changes field to each value in turn and applies each change. It stops
// at a change that replaces the resource. For a field that only Delete sends,
// it then deletes the resource.
func apply(t *testing.T, r *schema.Resource, fx Fixture, field string, values []any, deleteOnly bool) run {
	meta, srv, state := fx.Start(t)
	if diff, err := Plan(t, r, meta, state, fx.Config); err != nil || (diff != nil && !diff.Empty()) {
		t.Fatalf("the Config of fixture %s does not match its state: %v %v", fx.Name, err, diff)
	}
	start := 0
	for _, v := range values {
		start = len(srv.Calls())
		config := set(t, fx.Config, strings.Split(field, "."), field, v).(map[string]any)
		if diags := r.Validate(terraform.NewResourceConfigRaw(config)); diags.HasError() {
			t.Fatalf("a change of %q to %#v is not valid: %v", field, v, diags)
		}
		diff, err := Plan(t, r, meta, state, config)
		if err != nil {
			t.Fatalf("plan a change of %q to %#v: %v", field, v, err)
		}
		if diff == nil || diff.Empty() {
			t.Fatalf("a change of %q to %#v plans no change", field, v)
		}
		if diff.RequiresNew() {
			return run{replaced: true}
		}
		newState, diags := r.Apply(context.Background(), state, diff, meta)
		if diags.HasError() {
			return run{problem: fmt.Sprintf("the update of %q to %#v fails: %v", field, v, diags)}
		}
		state = newState
	}
	res := run{update: writes(srv.Calls()[start:])}
	if !deleteOnly {
		return res
	}

	start = len(srv.Calls())
	if diags := Destroy(t, r, meta, state); diags.HasError() {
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

// lookup returns the value of the field at path in config. ok is false when
// the field is not set.
func lookup(t testing.TB, config map[string]any, path string) (any, bool) {
	t.Helper()
	var v any = config
	for _, p := range strings.Split(path, ".") {
		block, ok := onlyBlock(t, path, v)
		if !ok {
			return nil, false
		}
		if v = block[p]; v == nil {
			return nil, false
		}
	}
	return v, true
}

// set returns a copy of in with the field at parts set to v.
func set(t testing.TB, in any, parts []string, path string, v any) any {
	t.Helper()
	if len(parts) == 0 {
		return v
	}
	block, ok := onlyBlock(t, path, in)
	if !ok {
		t.Fatalf("the config of the fixture has no block for %q", path)
	}
	out := maps.Clone(block)
	out[parts[0]] = set(t, block[parts[0]], parts[1:], path, v)
	if _, isList := in.([]any); isList {
		return []any{out}
	}
	return out
}

// onlyBlock returns v as a block: v itself, or the only element of a list of
// blocks. ok is false when v is not a block.
func onlyBlock(t testing.TB, path string, v any) (block map[string]any, ok bool) {
	t.Helper()
	switch v := v.(type) {
	case map[string]any:
		return v, true
	case []any:
		if len(v) != 1 {
			t.Fatalf("the config of a fixture must have one block on the path %s, not %d", path, len(v))
		}
		block, ok := v[0].(map[string]any)
		return block, ok
	}
	return nil, false
}

// next returns new value n of a field: a changed string or number, the
// inverted bool or the old bool, a list with one more element or a map with
// one more key.
func next(t testing.TB, field string, v any, n int) any {
	t.Helper()
	switch v := v.(type) {
	case string:
		return v + "-" + strconv.Itoa(n)
	case int:
		return v + n
	case float64:
		return v + float64(n)/100
	case bool:
		if n == 1 {
			return !v
		}
		return v
	case []any:
		if len(v) > 0 {
			if _, isBlock := v[0].(map[string]any); !isBlock {
				return append(slices.Clone(v), next(t, field, v[len(v)-1], n))
			}
		}
	case map[string]any:
		out := maps.Clone(v)
		out["providertest"] = strconv.Itoa(n)
		return out
	}
	t.Fatalf("no new value for %q, which is %#v. Give two values in Fixture.Values", field, v)
	return nil
}
