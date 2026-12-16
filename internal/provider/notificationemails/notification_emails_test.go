package notificationemails

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/provider/providertest"
	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

const emailsPath = "/account/1/notifications/email"

func emailsConfig(emails ...string) map[string]any {
	list := make([]any, len(emails))
	for i, e := range emails {
		list[i] = e
	}
	return map[string]any{"emails": list}
}

// emailsState returns a state with emails. The flatmap keys of a set have
// hashes, so the SDK makes them.
func emailsState(t testing.TB, id string, emails ...string) *terraform.InstanceState {
	t.Helper()
	d := ResourceNotificationEmails().Data(providertest.State(id, nil))
	require.NoError(t, d.Set("emails", emails))
	return d.State()
}

type setRequest struct {
	Emails []string `json:"emails"`
}

func TestCreateNotificationEmails(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodPost, emailsPath, map[string]any{})

	state, diags := providertest.Apply(t, ResourceNotificationEmails(), srv.Client(t), nil,
		emailsConfig("ops@example.com", "Dev Team <dev@example.com>"))

	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "1", state.ID)
	posts := srv.CallsTo(http.MethodPost, emailsPath)
	require.Len(t, posts, 1)
	require.ElementsMatch(t, []string{"ops@example.com", "Dev Team <dev@example.com>"},
		scyllatest.Body[setRequest](t, posts[0]).Emails)
}

// The API returns the addresses in any order. The plan after a read must
// have no change.
func TestReadNotificationEmailsInOtherOrder(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, emailsPath, map[string]any{
		"email":  "b@example.com",
		"emails": []string{"b@example.com", "Ops <a@example.com>"},
	})
	r := ResourceNotificationEmails()

	state, diags := providertest.Read(t, r, srv.Client(t), emailsState(t, "1", "Ops <a@example.com>", "b@example.com"))
	require.False(t, diags.HasError(), "%v", diags)

	diff, err := providertest.Plan(t, r, srv.Client(t), state, emailsConfig("Ops <a@example.com>", "b@example.com"))
	require.NoError(t, err)
	require.True(t, diff.Empty(), "the plan has a change: %#v", diff)
}

func TestUpdateNotificationEmails(t *testing.T) {
	t.Parallel()
	providertest.CheckInPlaceFields(t, "scylladbcloud_notification_emails", ResourceNotificationEmails(), providertest.Fixture{
		Name:   "emails",
		Config: emailsConfig("ops@example.com"),
		Start: func(t *testing.T) (any, *scyllatest.Server, *terraform.InstanceState) {
			srv := scyllatest.New(t)
			srv.Reply(http.MethodPost, emailsPath, map[string]any{})
			return srv.Client(t), srv, emailsState(t, "1", "ops@example.com")
		},
		Values: map[string][2]any{
			"emails": {[]any{"dev@example.com"}, []any{"ops@example.com", "dev@example.com"}},
		},
	})
}

// An import can set any ID, and a new provider token can be of another
// account. The read must not take the list of the account of the token.
func TestReadNotificationEmailsOfOtherAccount(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)

	_, diags := providertest.Read(t, ResourceNotificationEmails(), srv.Client(t), emailsState(t, "2", "ops@example.com"))

	require.Len(t, diags, 1)
	require.Equal(t, `The notification emails ID "2" is not the account ID 1 of the provider token`, diags[0].Summary)
	require.Empty(t, srv.Calls())
}

// A plan with -refresh=false skips Read, so Update must not change the list
// of the account of the provider token.
func TestUpdateNotificationEmailsOfOtherAccount(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)

	_, diags := providertest.Apply(t, ResourceNotificationEmails(), srv.Client(t),
		emailsState(t, "2", "ops@example.com"), emailsConfig("dev@example.com"))

	require.Len(t, diags, 1)
	require.Equal(t, `The notification emails ID "2" is not the account ID 1 of the provider token`, diags[0].Summary)
	require.Empty(t, srv.Calls())
}

// The API cannot remove all addresses. Destroy sends nothing and warns.
func TestDestroyNotificationEmails(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)

	diags := providertest.Destroy(t, ResourceNotificationEmails(), srv.Client(t), emailsState(t, "1", "ops@example.com"))

	require.Len(t, diags, 1)
	require.Equal(t, diag.Warning, diags[0].Severity)
	require.Equal(t, "The notification emails of account 1 did not change", diags[0].Summary)
	require.Empty(t, srv.Calls())
}
