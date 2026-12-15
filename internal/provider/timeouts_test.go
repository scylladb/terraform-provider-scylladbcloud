package provider

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/xfail"
)

// TestTimeoutsApply checks that each resource and data source with a
// "timeouts" block uses the *Context functions. The SDK applies a timeout
// only to these functions. It ignores the timeout for the *WithoutTimeout
// functions, so the user value has no effect.
func TestTimeoutsApply(t *testing.T) {
	t.Parallel()

	p := New(context.Background())
	xfail.Run(t, "the data sources apply timeouts.read", func(t *xfail.T) {
		check := func(kind string, m map[string]*schema.Resource) {
			for _, name := range slices.Sorted(maps.Keys(m)) {
				r := m[name]
				if r.Timeouts == nil {
					continue
				}
				for _, f := range []struct {
					name string
					set  bool
				}{
					{"CreateWithoutTimeout", r.CreateWithoutTimeout != nil},
					{"ReadWithoutTimeout", r.ReadWithoutTimeout != nil},
					{"UpdateWithoutTimeout", r.UpdateWithoutTimeout != nil},
					{"DeleteWithoutTimeout", r.DeleteWithoutTimeout != nil},
				} {
					if f.set {
						t.Errorf("%s %s has a timeouts block but sets %s. Use the *Context function", kind, name, f.name)
					}
				}
			}
		}
		check("resource", p.ResourcesMap)
		check("data source", p.DataSourcesMap)
	})
}
