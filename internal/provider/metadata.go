package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

// errNoMetadata is the error of a function that needs the deployment
// metadata when the provider configuration sets metadata to false.
var errNoMetadata = errors.New(`the provider did not load the deployment metadata: remove "metadata = false" from the provider configuration`)

// requireMetadata makes the plan and the other functions of the managed
// resource r fail with errNoMetadata when the provider configuration sets
// metadata to false. Without the metadata some of them panic, and without
// the account ID most of them send requests for account 0. The check is on
// all of them, also on the few that need neither. The check in the plan
// stops a create or an update before the apply. Terraform does not plan a
// delete, so the delete has its own check.
func requireMetadata(r *schema.Resource) *schema.Resource {
	customizeDiff := r.CustomizeDiff
	r.CustomizeDiff = func(ctx context.Context, d *schema.ResourceDiff, meta any) error {
		if err := checkMetadata(meta); err != nil {
			return err
		}
		if customizeDiff == nil {
			return nil
		}
		return customizeDiff(ctx, d, meta)
	}
	requireMetadataCalls(r)
	return r
}

// requireMetadataDataSource is requireMetadata for the data source r. It
// has no plan check: Terraform reads a data source at plan, and the SDK
// does not let a data source have a plan function.
func requireMetadataDataSource(r *schema.Resource) *schema.Resource {
	requireMetadataCalls(r)
	return r
}

// requireMetadataCalls adds the check to the create, read, update, delete,
// import and state upgrade functions of r.
func requireMetadataCalls(r *schema.Resource) {
	r.CreateContext = requireMetadataCRUD(r.CreateContext)
	r.ReadContext = requireMetadataCRUD(r.ReadContext)
	r.UpdateContext = requireMetadataCRUD(r.UpdateContext)
	r.DeleteContext = requireMetadataCRUD(r.DeleteContext)
	r.CreateWithoutTimeout = requireMetadataCRUD(r.CreateWithoutTimeout)
	r.ReadWithoutTimeout = requireMetadataCRUD(r.ReadWithoutTimeout)
	r.UpdateWithoutTimeout = requireMetadataCRUD(r.UpdateWithoutTimeout)
	r.DeleteWithoutTimeout = requireMetadataCRUD(r.DeleteWithoutTimeout)

	if r.Importer != nil && r.Importer.StateContext != nil {
		importState := r.Importer.StateContext
		r.Importer.StateContext = func(ctx context.Context, d *schema.ResourceData, meta any) ([]*schema.ResourceData, error) {
			if err := checkMetadata(meta); err != nil {
				return nil, err
			}
			return importState(ctx, d, meta)
		}
	}

	for i := range r.StateUpgraders {
		upgrade := r.StateUpgraders[i].Upgrade
		r.StateUpgraders[i].Upgrade = func(ctx context.Context, state map[string]any, meta any) (map[string]any, error) {
			if err := checkMetadata(meta); err != nil {
				return nil, err
			}
			return upgrade(ctx, state, meta)
		}
	}
}

func requireMetadataCRUD[F ~func(context.Context, *schema.ResourceData, any) diag.Diagnostics](f F) F {
	if f == nil {
		return nil
	}
	return func(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
		if err := checkMetadata(meta); err != nil {
			return diagerr.Errorf(diagerr.Config(err), "The provider has no deployment metadata")
		}
		return f(ctx, d, meta)
	}
}

// checkMetadata returns errNoMetadata if the client in meta has no
// deployment metadata. The client loads the metadata and the account ID
// together, or fails, so the account ID is then missing too.
func checkMetadata(meta any) error {
	if meta.(*scylla.Client).Meta == nil {
		return errNoMetadata
	}
	return nil
}
