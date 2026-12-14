package cluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/schemautils"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla"
)

// The values of client_encryption_mode, and the API modes that they stand for.
const (
	encryptionModeRequired = "required" // API "encrypted": TLS only.
	encryptionModeOptional = "optional" // API "both": TLS and plaintext.
	encryptionModeDisabled = "disabled" // API "unencrypted": plaintext only. The API does not accept it.
)

var encryptionModeToAPI = map[string]string{
	encryptionModeRequired: "encrypted",
	encryptionModeOptional: "both",
	encryptionModeDisabled: "unencrypted",
}

// encryptionModeFromAPI returns the client_encryption_mode value of the API
// mode. A mode that the provider does not know, or no mode, goes to the state
// as the API sends it. A guessed value could hide a change made outside
// Terraform.
func encryptionModeFromAPI(apiMode string) string {
	for mode, m := range encryptionModeToAPI {
		if m == apiMode {
			return mode
		}
	}
	return apiMode
}

// setEncryptionMode sets client_encryption_mode of the cluster to mode and
// waits for the end of the request. When the cluster already has the value,
// it calls no API that changes the cluster, because the API refuses to set
// the current mode. If it fails, applied tells whether the API may have
// changed the mode.
func setEncryptionMode(ctx context.Context, c *scylla.Client, clusterID int64, mode string) (applied bool, err error) {
	if err := c.AwaitNoInProgressRequests(ctx, clusterID); err != nil {
		return false, err
	}

	cluster, err := c.GetCluster(ctx, clusterID)
	if err != nil {
		return false, err
	}
	current := encryptionModeFromAPI(cluster.EncryptionMode)
	if current == mode {
		return false, nil
	}

	tflog.Debug(ctx, "Changing client_encryption_mode of the cluster", map[string]interface{}{
		"cluster_id": clusterID,
		"old":        current,
		"new":        mode,
	})

	r, err := c.SetClientEncryptionMode(ctx, clusterID, encryptionModeToAPI[mode])
	if err != nil {
		return scylla.MayHaveRun(err) && !scylla.IsEncryptionModeRefusedErr(err), err
	}

	end, err := c.WaitClusterRequestEnd(ctx, r.ID)
	if err != nil {
		return true, requestRunningError{err}
	}
	if err := end.Err(); err != nil {
		return true, requestEndedError{err}
	}
	return true, nil
}

// requestRunningError is the error of a wait for a mode request that stopped
// before the request ended, for example at the timeout.
type requestRunningError struct{ error }

func (e requestRunningError) Unwrap() error { return e.error }

// requestEndedError is the error of a mode request that ended and did not
// complete.
type requestEndedError struct{ error }

func (e requestEndedError) Unwrap() error { return e.error }

// encryptionModeAction returns what the user can do after setEncryptionMode
// failed with err. The API sets the new mode before the rolling restart of
// the nodes, and does not set the old mode back when the restart fails. So
// after the request starts, the read can show the new mode, and the next
// apply does not send the change again.
func encryptionModeAction(err error) string {
	switch {
	case errors.As(err, new(requestRunningError)):
		return "The request continues in ScyllaDB Cloud, with a rolling restart of the nodes. " +
			"The cluster can already show the new mode, so the next apply does not send the change again. " +
			"To wait for the end of the request, set a longer timeout in the timeouts block. " +
			"If the request fails, contact ScyllaDB Cloud support and give them the request ID."
	case errors.As(err, new(requestEndedError)):
		return "The cluster can show the new mode while some nodes still use the old one. " +
			"Then the next apply does not send the change again. " +
			"Contact ScyllaDB Cloud support and give them the request ID."
	default:
		return ""
	}
}

// createReadReserve is the time that create keeps for the read after
// createEncryptionMode.
const createReadReserve = 2 * time.Minute

// createEncryptionMode sets client_encryption_mode of a cluster that create
// made. The API does not accept the mode in the create request. A failure
// here is a warning: an error would taint the new cluster, and the next apply
// would replace it. The read after it stores the real mode, so the next plan
// shows the change again. For the same reason, the read must have time left
// when the change uses all of its time.
func createEncryptionMode(ctx context.Context, d *schema.ResourceData, c *scylla.Client, clusterID int64) diag.Diagnostics {
	mode, ok := d.GetOk("client_encryption_mode")
	if !ok {
		return nil
	}
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-createReadReserve))
		defer cancel()
	}
	if _, err := setEncryptionMode(ctx, c, clusterID, mode.(string)); err != nil {
		action := encryptionModeAction(err)
		if action == "" {
			action = "Run apply again to set it."
		}
		return diag.Diagnostics{{
			Severity: diag.Warning,
			Summary:  fmt.Sprintf("Cluster %d was created, but the change of its client_encryption_mode to %q did not complete", clusterID, mode),
			Detail:   err.Error() + "\n\n" + action,
		}}
	}
	return nil
}

// updateEncryptionMode changes client_encryption_mode of the cluster in
// place. When the API surely did not change the mode, the state keeps the old
// value.
func updateEncryptionMode(ctx context.Context, d *schema.ResourceData, c *scylla.Client) diag.Diagnostics {
	oldMode, newMode := d.GetChange("client_encryption_mode")
	keepMode := func(diags diag.Diagnostics) diag.Diagnostics {
		return append(diags, diagerr.Internal(schemautils.Set(d, "client_encryption_mode", oldMode))...)
	}
	const failed = "Cannot set client_encryption_mode of cluster %d to %q"

	clusterID, diags := diagerr.ParseID(d.Id(), "cluster")
	if diags != nil {
		return keepMode(diags)
	}

	applied, err := setEncryptionMode(ctx, c, clusterID, newMode.(string))
	if err == nil {
		return nil
	}
	if diags := clusterDeletedDiag(clusterID, err); diags != nil {
		return keepMode(diags)
	}
	if action := encryptionModeAction(err); action != "" {
		diags = diagerr.WithAction(err, action, failed, clusterID, newMode)
	} else {
		diags = diagerr.Errorf(err, failed, clusterID, newMode)
	}
	if applied {
		return diags
	}
	return keepMode(diags)
}
