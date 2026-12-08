package scylla

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/scylladb/terraform-provider-scylladbcloud/internal/scylla/model"
)

func TestIsEncryptionDisabledErr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error"},
		{name: "plain error", err: errors.New("boom")},
		{name: "other api error", err: &APIError{Code: "041200"}},
		{name: "encryption disabled", err: &APIError{Code: "041201"}, want: true},
		{name: "wrapped encryption disabled", err: fmt.Errorf("read cluster: %w", &APIError{Code: "041201"}), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, IsEncryptionDisabledErr(tt.err))
		})
	}
}

func TestIsDeletedErrors(t *testing.T) {
	t.Parallel()
	wrap := func(err *APIError) error { return fmt.Errorf("read: %w", err) }

	require.True(t, IsClusterDeletedErr(wrap(&APIError{Message: "CLUSTER_DELETED"})))
	require.False(t, IsClusterDeletedErr(errors.New("CLUSTER_DELETED")))
	require.True(t, IsClusterConnectionDeletedErr(wrap(&APIError{Code: "083002"})))
	require.False(t, IsClusterConnectionDeletedErr(&APIError{Code: "083001"}))
	require.True(t, IsDeletedErr(wrap(&APIError{Code: "040001"})))
	require.False(t, IsDeletedErr(&APIError{Code: "040002"}))
}

func TestClusterDeleteStateOf(t *testing.T) {
	t.Parallel()
	wrap := func(err *APIError) error { return fmt.Errorf("read: %w", err) }

	for _, tt := range []struct {
		name string
		cl   *model.Cluster
		err  error
		want ClusterDeleteState
	}{
		{name: "040001", err: wrap(&APIError{Code: "040001"}), want: ClusterDeleted},
		{name: "status DELETED", cl: &model.Cluster{Status: "DELETED"}, want: ClusterDeleted},
		{name: "CLUSTER_DELETED", err: wrap(&APIError{Message: "CLUSTER_DELETED"}), want: ClusterDeleting},
		{name: "ACTIVE", cl: &model.Cluster{Status: "ACTIVE"}, want: ClusterNotDeleted},
		{name: "other error", err: &APIError{Code: "040023"}, want: ClusterNotDeleted},
		{name: "status DELETED with other error", cl: &model.Cluster{Status: "DELETED"}, err: &APIError{Code: "040023"}, want: ClusterNotDeleted},
		{name: "no cluster read", want: ClusterNotDeleted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, ClusterDeleteStateOf(tt.cl, tt.err))
		})
	}
}

func TestIsForbiddenErr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error"},
		{name: "plain error", err: errors.New("Forbidden")},
		{name: "other api error", err: &APIError{Code: "040901"}},
		{name: "forbidden", err: &APIError{Code: "000002"}, want: true},
		{name: "wrapped forbidden", err: fmt.Errorf("delete rule: %w", &APIError{Code: "000002"}), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, IsForbiddenErr(tt.err))
		})
	}
}

func TestIsEncryptionAtRestUnavailableErr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error"},
		{name: "plain error", err: errors.New("boom")},
		{name: "invalid encryption parameter", err: &APIError{Code: "040733"}},
		{name: "encryption at rest unavailable", err: &APIError{Code: "040723"}, want: true},
		{name: "wrapped encryption at rest unavailable", err: fmt.Errorf("create cluster: %w", &APIError{Code: "040723"}), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, IsEncryptionAtRestUnavailableErr(tt.err))
		})
	}
}
