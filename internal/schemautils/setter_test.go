package schemautils_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
)

func TestSetter(t *testing.T) {
	// With TF_ACC set, ResourceData.Set panics on an error.
	t.Setenv("TF_ACC", "")
	d := schema.TestResourceDataRaw(t, map[string]*schema.Schema{
		"name":  {Type: schema.TypeString, Optional: true},
		"count": {Type: schema.TypeInt, Optional: true},
	}, nil)
	s := schemautils.NewSetter(d)

	s.Set("name", "a")
	require.NoError(t, s.Err())

	s.Set("count", "not a number")
	s.Set("unknown", 1)
	s.Set("name", "b")

	require.ErrorContains(t, s.Err(), `failed to set "count" in the state`)
	require.ErrorContains(t, s.Err(), `failed to set "unknown" in the state`)
	require.Equal(t, "b", d.Get("name"))
}
