package privateconn

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// SuppressCase ignores a change in letter case only, for a datacenter name
// that the API matches in any letter case but returns in its own.
func SuppressCase(_, oldValue, newValue string, _ *schema.ResourceData) bool {
	return strings.EqualFold(oldValue, newValue)
}

// StatusDiff is a CustomizeDiff function for a resource with a computed
// status attribute. It plans a new status for a connection whose last known
// status is not a final one, so that a refresh and apply of an unchanged
// configuration shows what the API says now: a FAILED or PENDING connection
// goes to Update, and a DELETING connection is replaced.
func StatusDiff(_ context.Context, d *schema.ResourceDiff, _ any) error {
	if d.Id() == "" {
		return nil
	}

	old, _ := d.GetChange("status")
	status, _ := old.(string)

	switch {
	case strings.EqualFold(status, "FAILED"), strings.EqualFold(status, "PENDING"):
		return d.SetNewComputed("status")
	case strings.EqualFold(status, "DELETING"):
		if err := d.SetNewComputed("status"); err != nil {
			return err
		}
		return d.ForceNew("status")
	}

	return nil
}
