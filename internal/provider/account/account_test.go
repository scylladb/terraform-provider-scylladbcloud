package account

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/scyllatest"
)

func TestDataSourceAccountRead(t *testing.T) {
	t.Parallel()
	srv := scyllatest.New(t)
	srv.Reply(http.MethodGet, "/account/default", map[string]any{
		"accountId":         2,
		"userId":            7,
		"name":              "TF Dev",
		"userAccountStatus": "ACTIVE",
		"role":              "MAINTAINER",
		"accountStatus":     "INACTIVE",
		"pricingPlan":       "",
	})
	d := DataSourceAccount().TestResourceData()

	diags := dataSourceAccountRead(context.Background(), d, srv.Client(t))

	require.False(t, diags.HasError(), "%v", diags)
	require.Equal(t, "2", d.Id())
	require.Equal(t, 2, d.Get("account_id"))
	require.Equal(t, "TF Dev", d.Get("name"))
	require.Equal(t, "INACTIVE", d.Get("status"))
	require.Equal(t, "MAINTAINER", d.Get("role"))
}

func TestDataSourceAccountCertificateRead(t *testing.T) {
	t.Parallel()
	const (
		path = "/account/1/certificate"
		pem  = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	)

	t.Run("certificate", func(t *testing.T) {
		t.Parallel()
		srv := scyllatest.New(t)
		srv.Reply(http.MethodGet, path, map[string]string{"format": "PEM", "content": pem})
		d := DataSourceAccountCertificate().TestResourceData()

		diags := dataSourceAccountCertificateRead(context.Background(), d, srv.Client(t))

		require.False(t, diags.HasError(), "%v", diags)
		require.Equal(t, "1", d.Id())
		require.Equal(t, pem, d.Get("ca_certificate"))
	})

	// The API sends UNKNOWN_ERROR when the account has no CA certificate.
	// The error must tell the user about this cause and about the
	// certificate of the cluster.
	t.Run("no certificate", func(t *testing.T) {
		t.Parallel()
		srv := scyllatest.New(t)
		srv.Error(http.MethodGet, path, "UNKNOWN_ERROR")
		d := DataSourceAccountCertificate().TestResourceData()

		diags := dataSourceAccountCertificateRead(context.Background(), d, srv.Client(t))

		require.True(t, diags.HasError())
		require.Equal(t, "Cannot read the CA certificate of account 1", diags[0].Summary)
		require.Contains(t, diags[0].Detail, "UNKNOWN_ERROR")
		require.Contains(t, diags[0].Detail, noAccountCA)
		require.Empty(t, d.Id())
	})

	t.Run("other error", func(t *testing.T) {
		t.Parallel()
		srv := scyllatest.New(t)
		srv.Error(http.MethodGet, path, "000002")
		d := DataSourceAccountCertificate().TestResourceData()

		diags := dataSourceAccountCertificateRead(context.Background(), d, srv.Client(t))

		require.True(t, diags.HasError())
		require.NotContains(t, diags[0].Detail, noAccountCA)
	})
}
