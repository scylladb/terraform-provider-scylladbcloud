package scylla

import (
	"context"
	"fmt"
	"net/http"
)

// GetNotificationEmails returns the addresses that get the notifications of
// all clusters of the account. When the account has no list, the API returns
// the addresses that it uses in place of the list, such as the address of an
// account admin.
func (c *Client) GetNotificationEmails(ctx context.Context) ([]string, error) {
	var result struct {
		Emails []string `json:"emails"`
	}

	path := fmt.Sprintf("/account/%d/notifications/email", c.AccountID)
	if err := c.get(ctx, path, &result); err != nil {
		return nil, err
	}
	return result.Emails, nil
}

// SetNotificationEmails replaces the notification addresses of the account
// with emails. The API refuses an empty list. A second call with the same
// list changes nothing, so the call uses Retry, not RetryOnce.
func (c *Client) SetNotificationEmails(ctx context.Context, emails []string) error {
	path := fmt.Sprintf("/account/%d/notifications/email", c.AccountID)
	req := map[string][]string{"emails": emails}
	return c.retryCall(ctx, c.Retry, http.MethodPost, path, req, nil)
}
