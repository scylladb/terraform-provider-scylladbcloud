package cluster

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestUpdateEncryptionMode(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	cl := scyllatest.Cluster(3)
	state := importCluster(t, srv, c, cl)
	require.Equal(t, encryptionModeOptional, state.Attributes["client_encryption_mode"])
	serveEncryptionModeChange(srv, cl)
	srv.ServeRequest(21, 3, "COMPLETED")

	config := standardConfig()
	config["client_encryption_mode"] = encryptionModeRequired
	diff, err := providertest.Plan(t, ResourceCluster(), c, state, config)
	require.NoError(t, err)
	require.False(t, diff.RequiresNew(), "a change of client_encryption_mode must not replace the cluster")

	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	puts := srv.CallsTo(http.MethodPut, encryptionModePath)
	require.Len(t, puts, 1)
	require.JSONEq(t, `{"mode":"encrypted"}`, string(puts[0].Body))
	require.Equal(t, encryptionModeRequired, state.Attributes["client_encryption_mode"])
}

// The API refuses to set the mode that the cluster has. The state can be
// older than the cluster, for example in a plan with -refresh=false.
func TestUpdateEncryptionModeAlreadySet(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	state := importCluster(t, srv, c, scyllatest.Cluster(3))
	required := scyllatest.Cluster(3)
	required.EncryptionMode = "encrypted"
	srv.ServeCluster(required)

	config := standardConfig()
	config["client_encryption_mode"] = encryptionModeRequired
	state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

	require.False(t, diags.HasError(), "%v", diags)
	require.Empty(t, srv.CallsTo(http.MethodPut, encryptionModePath))
	require.Equal(t, encryptionModeRequired, state.Attributes["client_encryption_mode"])
}

// When the API surely did not change the mode, the state keeps the old
// value. A failed request can have changed the mode, so the state gets the
// new value, and the next refresh reads the real one.
func TestUpdateEncryptionModeFails(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		serve      func(*scyllatest.Server)
		wantErr    string
		wantAction string
		wantMode   string
	}{
		{
			name: "the API refuses the change",
			serve: func(srv *scyllatest.Server) {
				srv.Error(http.MethodPut, encryptionModePath, "041500")
			},
			wantErr:  "API error 041500: Unable to change encryption mode",
			wantMode: encryptionModeOptional,
		},
		{
			name: "the request fails",
			serve: func(srv *scyllatest.Server) {
				srv.Reply(http.MethodPut, encryptionModePath, model.ClusterRequest{ID: 21, Status: "QUEUED"})
				srv.ServeRequest(21, 3, "FAILED")
			},
			wantErr: "cluster request ID 21 failed",
			// The API can show the new mode, so the next apply does not
			// send the change again.
			wantAction: "Contact ScyllaDB Cloud support and give them the request ID.",
			wantMode:   encryptionModeRequired,
		},
		{
			// A wait that stops before the end of the request, as at the
			// timeout. The request continues, so "apply again" is wrong.
			name: "the wait stops before the request ends",
			serve: func(srv *scyllatest.Server) {
				srv.Reply(http.MethodPut, encryptionModePath, model.ClusterRequest{ID: 21, Status: "QUEUED"})
				srv.ServeRequest(21, 3, "UNKNOWN")
			},
			wantErr:    `cluster request ID 21 has unknown status "UNKNOWN"`,
			wantAction: "The request continues in ScyllaDB Cloud",
			wantMode:   encryptionModeRequired,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			state := importCluster(t, srv, c, scyllatest.Cluster(3))
			tt.serve(srv)

			config := standardConfig()
			config["client_encryption_mode"] = encryptionModeRequired
			state, diags := providertest.Apply(t, ResourceCluster(), c, state, config)

			require.True(t, diags.HasError())
			require.Equal(t, `Cannot set client_encryption_mode of cluster 3 to "required"`, diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
			require.Contains(t, diags[0].Detail, tt.wantAction)
			require.Equal(t, tt.wantMode, state.Attributes["client_encryption_mode"])
		})
	}
}

// The create request has no encryption mode, so create sets it after the
// cluster is ACTIVE. If that fails, the new cluster must not be replaced.
func TestCreateClusterEncryptionMode(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		fail     bool
		wantMode string
		wantWarn bool
	}{
		{name: "sets the mode", wantMode: encryptionModeRequired},
		{name: "a failure is a warning", fail: true, wantMode: encryptionModeOptional, wantWarn: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			c := srv.MetaClient(t)
			cl := scyllatest.Cluster(3)
			srv.Reply(http.MethodPost, createPath, map[string]any{"requestId": createRequestID})
			srv.ServeRequest(createRequestID, 3, "COMPLETED")
			serveCluster(srv, cl)
			serveEncryptionModeChange(srv, cl)
			srv.ServeRequest(21, 3, "COMPLETED")
			if tt.fail {
				srv.Error(http.MethodPut, encryptionModePath, "041500")
			}

			config := standardConfig()
			config["client_encryption_mode"] = encryptionModeRequired
			state, diags := providertest.Apply(t, ResourceCluster(), c, nil, config)

			require.False(t, diags.HasError(), "%v", diags)
			require.Equal(t, tt.wantWarn, len(diags) == 1 && diags[0].Severity == diag.Warning, "%v", diags)
			require.Len(t, srv.CallsTo(http.MethodPut, encryptionModePath), 1)
			require.Equal(t, "3", state.ID)
			require.Equal(t, tt.wantMode, state.Attributes["client_encryption_mode"])
		})
	}
}

// State from a release without client_encryption_mode, and a configuration
// without it, plan no change, with and without a refresh.
func TestEncryptionModeUpgradePlansNoChange(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	c := srv.MetaClient(t)
	cl := scyllatest.Cluster(3)
	cl.EncryptionMode = "unencrypted"
	refreshed := importCluster(t, srv, c, cl)
	refreshed.Attributes["backup_retention_days"] = "1"
	require.Equal(t, encryptionModeDisabled, refreshed.Attributes["client_encryption_mode"])
	old := refreshed.DeepCopy()
	delete(old.Attributes, "client_encryption_mode")

	for name, state := range map[string]*terraform.InstanceState{"refresh": refreshed, "no refresh": old} {
		diff, err := providertest.Plan(t, ResourceCluster(), c, state, standardConfig())
		require.NoError(t, err, name)
		require.True(t, diff.Empty(), "%s: %v", name, diff)
	}
}
