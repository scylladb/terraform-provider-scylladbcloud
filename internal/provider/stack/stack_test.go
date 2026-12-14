package stack

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/diagerr"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const (
	stackID     = "stack-1"
	stackSecret = "secret"
)

func signature(body []byte) string {
	mac := hmac.New(sha256.New, []byte(stackSecret))
	mac.Write(body)
	return "v1." + hex.EncodeToString(mac.Sum(nil))
}

// serveWebhook accepts stack events signed with the stack secret.
func serveWebhook(t *testing.T, srv *scyllatest.Server) {
	srv.Handle(http.MethodPost, "/", func(r *http.Request, body []byte) scyllatest.Response {
		user, digest, ok := r.BasicAuth()
		if !ok || user != stackID || digest != signature(body) {
			t.Errorf("the stack event has a wrong signature: %q %q", user, digest)
			return scyllatest.Response{Status: http.StatusUnauthorized}
		}
		return scyllatest.Response{}
	})
}

func events(t *testing.T, srv *scyllatest.Server) []model.Stack {
	var out []model.Stack
	for _, c := range srv.CallsTo(http.MethodPost, "/") {
		out = append(out, scyllatest.Body[model.Stack](t, c))
	}
	return out
}

// Each change of the resource sends one signed event with the attributes.
func TestStackEvents(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	serveWebhook(t, srv)
	c := srv.ClientWithToken(t, stackID+":"+stackSecret)

	state, diags := providertest.Apply(t, ResourceStack(), c, nil, map[string]any{"attributes": map[string]any{"network": "a"}})
	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, stackID, state.ID)

	state, diags = providertest.Apply(t, ResourceStack(), c, state, map[string]any{"attributes": map[string]any{"network": "b"}})
	require.False(t, diags.HasError(), "%v", diags)

	diags = providertest.Destroy(t, ResourceStack(), c, state)
	require.False(t, diags.HasError(), "%v", diags)

	require.Equal(t, []model.Stack{
		{RequestType: "Create", ResourceProperties: map[string]any{"network": "a"}},
		{RequestType: "Update", ResourceProperties: map[string]any{"network": "b"}},
		{RequestType: "Delete", ResourceProperties: map[string]any{"network": "b"}},
	}, events(t, srv))
}

func TestStackErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		token   string
		wantErr string
	}{
		{
			name:    "token without secret",
			token:   stackID,
			wantErr: "the provider token is not in the format \"<stack ID>:<stack secret>\"\n\n" + diagerr.Configure,
		},
		{name: "API rejects the event", token: stackID + ":" + stackSecret, wantErr: "unexpected status code 401"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := scyllatest.New(t)
			srv.Fail(http.MethodPost, "/", http.StatusUnauthorized, "")

			state, diags := providertest.Apply(t, ResourceStack(), srv.ClientWithToken(t, tt.token), nil,
				map[string]any{"attributes": map[string]any{"network": "a"}})

			require.True(t, diags.HasError())
			require.Equal(t, "Cannot create the stack", diags[0].Summary)
			require.Contains(t, diags[0].Detail, tt.wantErr)
			require.Nil(t, state)
		})
	}
}

func TestUpdateStack(t *testing.T) {
	t.Parallel()

	providertest.CheckInPlaceFields(t, "scylladbcloud_stack", ResourceStack(), providertest.Fixture{
		Name:   "stack",
		Config: map[string]any{"attributes": map[string]any{"a": "old"}},
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			serveWebhook(t, srv)
			state := providertest.State(stackID, map[string]string{"attributes.%": "1", "attributes.a": "old"})
			return srv.ClientWithToken(t, stackID+":"+stackSecret), srv, state
		},
	})
}
