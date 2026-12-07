package provider

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
)

// TestFieldsReplaceOrUpdate checks that a unit test calls
// providertest.CheckInPlaceFields for each resource that has a field without
// ForceNew, and that each field in providertest.BrokenFields is such a field.
func TestFieldsReplaceOrUpdate(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("*", "*_test.go"))
	require.NoError(t, err)
	var sources strings.Builder
	for _, path := range files {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		sources.Write(b)
	}
	tests := sources.String()

	resources := New(context.Background()).ResourcesMap
	for _, name := range slices.Sorted(maps.Keys(providertest.BrokenFields)) {
		if resources[name] == nil {
			t.Errorf("%s is not a resource. Remove it from BrokenFields", name)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(resources)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			updatable := providertest.UpdatableFields(resources[name].Schema, "")
			call := fmt.Sprintf("providertest.CheckInPlaceFields(t, %q,", name)
			if len(updatable) > 0 && !strings.Contains(tests, call) {
				t.Errorf("the fields %v are not ForceNew, and no unit test calls %s ...). Add one", updatable, call)
			}
			for _, field := range providertest.BrokenFields[name] {
				if !slices.Contains(updatable, field) {
					t.Errorf("%q is ForceNew or not a field the user can set. Remove it from BrokenFields", field)
				}
			}
		})
	}
}
