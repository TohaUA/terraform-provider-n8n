package client

import (
	"context"
	"net/http"
	"net/url"
)

// AIPreference has a UserID in the scope "user" and a ProjectID in the scope
// "project".
type AIPreference struct {
	ID        string  `json:"id,omitempty"`
	Content   string  `json:"content"`
	Scope     string  `json:"scope"`
	UserID    *string `json:"userId"`
	ProjectID *string `json:"projectId"`
}

func aiPreferencePath(id string) string { return "/ai-preferences/" + url.PathEscape(id) }

// CreateAIPreference uses the owner of the API key if the scope is "user" and p
// names nobody.
func (c *Client) CreateAIPreference(ctx context.Context, p AIPreference) (*AIPreference, error) {
	p.ID = ""
	var out AIPreference
	err := c.do(ctx, request{method: http.MethodPost, path: "/ai-preferences", in: p, out: &out, idempotent: true})
	return &out, explainFeatureOff(err, "AI preferences")
}

func (c *Client) GetAIPreference(ctx context.Context, id string) (*AIPreference, error) {
	var out AIPreference
	err := c.do(ctx, request{method: http.MethodGet, path: aiPreferencePath(id), out: &out})
	return &out, explainFeatureOff(err, "AI preferences")
}

// UpdateAIPreference replaces the preference. Unlike a create, it needs the user
// of a user preference.
func (c *Client) UpdateAIPreference(ctx context.Context, id string, p AIPreference) error {
	p.ID = ""
	err := c.do(ctx, request{method: http.MethodPut, path: aiPreferencePath(id), in: p})
	return explainFeatureOff(err, "AI preferences")
}

func (c *Client) DeleteAIPreference(ctx context.Context, id string) error {
	err := c.do(ctx, request{method: http.MethodDelete, path: aiPreferencePath(id)})
	return explainFeatureOff(err, "AI preferences")
}
