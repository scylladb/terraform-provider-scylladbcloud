package schemautils

import (
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// SuppressCaseDiff ignores a change in letter case only, for names that the
// API finds in any letter case but returns in its own.
func SuppressCaseDiff(_, oldValue, newValue string, _ *schema.ResourceData) bool {
	return strings.EqualFold(oldValue, newValue)
}

// ConvertListToConcrete converts schema list, which is provided as []any to a slice of concrete type.
func ConvertListToConcrete[T any](list any) ([]T, error) {
	schemaList, ok := list.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected type %T", list)
	}

	var out []T
	for _, listItem := range schemaList {
		listItemConcrete, ok := listItem.(T)
		if !ok {
			return nil, fmt.Errorf("unexpected type %T", listItem)
		}

		out = append(out, listItemConcrete)
	}

	return out, nil
}

func ConvertMapToConcrete[T any](mapVal map[string]interface{}) map[string]T {
	out := make(map[string]T, len(mapVal))
	for key, val := range mapVal {
		out[key] = val.(T)
	}
	return out
}

func ConvertMapFromConcrete[T any](mapVal map[string]T) map[string]interface{} {
	out := make(map[string]interface{}, len(mapVal))
	for key, val := range mapVal {
		out[key] = val
	}
	return out
}

func LowerCaseMapKeys[T any](mapVal map[string]T) map[string]T {
	out := make(map[string]T, len(mapVal))
	for key, val := range mapVal {
		out[strings.ToLower(key)] = val
	}
	return out
}
