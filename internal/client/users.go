package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// User has no field for the invite link, because whoever holds the link can
// take over the account.
type User struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	IsPending bool   `json:"isPending"`
}

var linkPattern = regexp.MustCompile(`https?://\S+|\S*token=\S*`)

func withoutLinks(s string) string { return linkPattern.ReplaceAllString(s, "[link removed]") }

func userPath(idOrEmail string) string { return "/users/" + url.PathEscape(idOrEmail) }

// inviteTimeout exceeds the 2 minutes that n8n waits for a mail server that does
// not answer. By then the account exists.
const inviteTimeout = 3 * time.Minute

// InviteUser returns a user together with an error when n8n created the
// account but could not send the invite.
//
// For an email with a pending invite n8n returns that user, ignores the role
// and reports success, so look the email up with GetUser first.
func (c *Client) InviteUser(ctx context.Context, email, role string) (*User, error) {
	var out []struct {
		User  User   `json:"user"`
		Error string `json:"error"`
	}
	in := []map[string]string{{"email": email, "role": role}}
	if err := c.do(ctx, request{method: http.MethodPost, path: "/users", in: in, out: &out, idempotent: true, timeout: inviteTimeout}); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			apiErr.Message = withoutLinks(apiErr.Message)
		}
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("n8n invited nobody: %s already has an account", email)
	}
	var user *User
	if out[0].User.ID != "" {
		user = &out[0].User
		// The answer leaves this out, but n8n never invites an active user.
		user.IsPending = true
	}
	if out[0].Error != "" {
		return user, errors.New(withoutLinks(out[0].Error))
	}
	if user == nil {
		return nil, errors.New("n8n returned no user for the invite")
	}
	return user, nil
}

func (c *Client) GetUser(ctx context.Context, idOrEmail string) (*User, error) {
	var out User
	err := c.do(ctx, request{method: http.MethodGet, path: userPath(idOrEmail), query: url.Values{"includeRole": {"true"}}, out: &out})
	return &out, err
}

// DeleteUser deletes the user's workflows and credentials too, unless
// transferProjectID names a project that takes them over.
func (c *Client) DeleteUser(ctx context.Context, id, transferProjectID string) error {
	r := request{method: http.MethodDelete, path: userPath(id)}
	if transferProjectID != "" {
		r.query = url.Values{"transferId": {transferProjectID}}
	}
	err := c.do(ctx, r)
	if transferProjectID == "" || !IsNotFound(err) {
		return err
	}
	// n8n answers 404 for a missing project as well, and callers take a 404 to
	// mean that the user is gone.
	if _, getErr := c.GetUser(ctx, id); IsNotFound(getErr) {
		return err
	}
	return errors.New(err.Error())
}
