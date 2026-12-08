package schemautils

import (
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// Set sets key to value in d. The error names key, so that the caller can
// return it with no more text.
func Set(d *schema.ResourceData, key string, value any) error {
	if err := d.Set(key, value); err != nil {
		return fmt.Errorf("failed to set %q in the state: %w", key, err)
	}
	return nil
}

// Setter sets values in a ResourceData and keeps their errors, so that a
// function can set many values and check the errors one time. The caller
// must check Err after the last Set.
type Setter struct {
	d   *schema.ResourceData
	err error
}

func NewSetter(d *schema.ResourceData) *Setter {
	return &Setter{d: d}
}

// Set does not stop on an error. Err returns all errors.
func (s *Setter) Set(key string, value any) {
	s.err = errors.Join(s.err, Set(s.d, key, value))
}

// Err returns the errors of all Set calls, or nil.
func (s *Setter) Err() error {
	return s.err
}
