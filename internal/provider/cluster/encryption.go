package cluster

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

// encryptionKeyProviders maps the cloud provider name to the pair of
// encryption-at-rest key providers the API accepts.
var encryptionKeyProviders = map[string]struct{ scyllaManaged, customerManaged string }{
	"aws": {model.EncryptionProviderScyllaAWS, model.EncryptionProviderAWS},
	"gcp": {model.EncryptionProviderScyllaGCP, model.EncryptionProviderGCP},
}

func isCustomerManagedKeyProvider(provider string) bool {
	return provider == model.EncryptionProviderAWS || provider == model.EncryptionProviderGCP
}

// expandEncryptionAtRest derives the API request object from the
// encryption_at_rest block. The key provider is derived from cloud so that
// users never have to restate AWS/GCP. A nil result means the field is left out
// of the request entirely, which is how encryption at rest is opted out of.
//
// Omitting the block selects a ScyllaDB-managed key, matching the desired default.
// Opting out takes an explicit "enabled = false".
func expandEncryptionAtRest(cloud string, raw interface{}) (*model.EncryptionAtRest, error) {
	block, configured := castToNestedBlock(raw)

	if configured {
		if enabled, _ := block["enabled"].(bool); !enabled {
			return nil, nil
		}
	}

	providers, ok := encryptionKeyProviders[strings.ToLower(cloud)]
	if !ok {
		if !configured {
			// The default must never fail a create for a cloud the user did
			// not ask to encrypt on.
			return nil, nil
		}
		return nil, diagerr.Config(fmt.Errorf("encryption at rest is not supported for cloud %q", cloud))
	}

	// key_id is Optional+Computed, but reading it off the diff is safe here:
	// create only ever runs against a null prior state - Terraform re-plans a
	// replacement with a null prior - so this is the configured key or nothing,
	// never a read of an outdated one.
	if keyID, _ := block["key_id"].(string); keyID != "" {
		return &model.EncryptionAtRest{Provider: providers.customerManaged, KeyID: keyID}, nil
	}

	return &model.EncryptionAtRest{Provider: providers.scyllaManaged}, nil
}

// flattenEncryptionAtRest always returns exactly one block, never an empty
// list. An unencrypted cluster reads back as "encryption_at_rest { enabled = false }".
// Returning an empty list would leave diffing against nothing forever.
func flattenEncryptionAtRest(raw *model.EncryptionAtRest) []map[string]interface{} {
	if raw == nil || raw.Provider == "" {
		return []map[string]interface{}{{
			"enabled":  false,
			"key_id":   "",
			"provider": "",
		}}
	}

	return []map[string]interface{}{{
		"enabled":  true,
		"key_id":   raw.KeyID,
		"provider": raw.Provider,
	}}
}

// encryptionKeyIDRegexp mirrors the pattern the backend router enforces on
// customer-managed key IDs.
var encryptionKeyIDRegexp = regexp.MustCompile(`^key-[a-zA-Z0-9]+$`)

// validateEncryptionAtRest checks the configured encryption_at_rest block.
//
// keyID must come from the raw configuration rather than from the diff because
// the diff falls back to the key ID reported by the API.
func validateEncryptionAtRest(cloud string, enabled bool, keyID string) error {
	if !enabled {
		if keyID != "" {
			return fmt.Errorf(`"key_id" cannot be set when "enabled" is false in the "encryption_at_rest" block`)
		}
		return nil
	}

	if keyID != "" && !encryptionKeyIDRegexp.MatchString(keyID) {
		return fmt.Errorf(`invalid "key_id" %q in the "encryption_at_rest" block, expected a portal key ID such as "key-deadbeef"`, keyID)
	}

	if _, ok := encryptionKeyProviders[strings.ToLower(cloud)]; !ok {
		return fmt.Errorf("encryption at rest is not supported for cloud %q", cloud)
	}

	return nil
}

// validateEncryptionKeyIDNotRemoved reports dropping a customer-managed
// "key_id" from the configuration as an error.
//
// "key_id" is Optional+Computed so that the key ID the API returns can be read
// back into state, and the SDK suppresses the diff when an Optional+Computed
// value disappears from the configuration. Encryption at rest is also
// create-time only, so the removal can neither be applied in place nor planned
// as a replacement. Reporting it avoids confusion compared to silently ignoring it.
func validateEncryptionKeyIDNotRemoved(d *schema.ResourceDiff) error {
	if d.Id() == "" {
		return nil
	}

	configuredKeyID, blockConfigured := configuredEncryptionAtRest(d.GetRawConfig())
	if !blockConfigured || configuredKeyID != "" {
		// Dropping the whole block is the documented Optional+Computed no-op,
		// the same as for every other read back attribute on this resource.
		return nil
	}

	// The key provider is Computed, so the diff reports it as unknown as soon
	// as the block appears in the configuration. Only the prior state says
	// which key the cluster actually uses.
	state, _ := d.GetChange("encryption_at_rest")
	block, ok := castToNestedBlock(state)
	if !ok {
		return nil
	}

	keyID, _ := block["key_id"].(string)
	provider, _ := block["provider"].(string)
	if keyID == "" || !isCustomerManagedKeyProvider(provider) {
		return nil
	}

	return fmt.Errorf(
		`"key_id" is missing from the "encryption_at_rest" block but the cluster uses customer-managed key %q; `+
			`encryption at rest cannot be changed after creation, so either restore "key_id" or recreate the cluster`,
		keyID,
	)
}

// configuredEncryptionAtRest returns encryption_at_rest[0].key_id from the raw configuration.
// It also reports whether the block is configured at all.
func configuredEncryptionAtRest(config cty.Value) (keyID string, configured bool) {
	if config.IsNull() || !config.IsKnown() {
		// Destroy plan condition.
		return "", false
	}

	blocks := config.GetAttr("encryption_at_rest")
	if blocks.IsNull() || !blocks.IsKnown() || blocks.LengthInt() == 0 {
		return "", false
	}

	value := blocks.Index(cty.NumberIntVal(0)).GetAttr("key_id")
	if value.IsNull() || !value.IsKnown() {
		return "", true
	}

	return value.AsString(), true
}
