package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// Credential never carries the secret data: n8n does not return it.
type Credential struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
}

type CredentialCreate struct {
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Description string         `json:"description,omitempty"`
	Data        map[string]any `json:"data"`
	ProjectID   string         `json:"projectId,omitempty"`
}

type CredentialUpdate struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Type may only be sent together with Data.
	Type string `json:"type,omitempty"`
	// Data replaces all stored data. Nil leaves it, and any OAuth tokens, alone.
	Data map[string]any `json:"data,omitempty"`
	// IsPartialData is sent as false together with Data, to replace instead of merge.
	IsPartialData *bool `json:"isPartialData,omitempty"`
}

func credentialPath(id, suffix string) string {
	return "/credentials/" + url.PathEscape(id) + suffix
}

func (c *Client) CreateCredential(ctx context.Context, in CredentialCreate) (*Credential, error) {
	var out Credential
	err := c.do(ctx, request{method: http.MethodPost, path: "/credentials", in: in, out: &out, idempotent: true})
	return &out, err
}

func (c *Client) GetCredential(ctx context.Context, id string) (*Credential, error) {
	var out Credential
	err := c.do(ctx, request{method: http.MethodGet, path: credentialPath(id, ""), out: &out})
	return &out, err
}

func (c *Client) UpdateCredential(ctx context.Context, id string, in CredentialUpdate) error {
	if in.Data != nil {
		partial := false
		in.IsPartialData = &partial
	}
	return c.do(ctx, request{method: http.MethodPatch, path: credentialPath(id, ""), in: in})
}

func (c *Client) DeleteCredential(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: credentialPath(id, "")})
}

func (c *Client) TransferCredential(ctx context.Context, id, projectID string) error {
	return c.do(ctx, request{method: http.MethodPut, path: credentialPath(id, "/transfer"), in: map[string]string{"destinationProjectId": projectID}})
}

// CredentialProjectID finds the owning project. Only the list endpoint reports it.
func (c *Client) CredentialProjectID(ctx context.Context, id string) (string, error) {
	type item struct {
		ID     string `json:"id"`
		Shared []struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"shared"`
	}
	all, err := listAll[item](ctx, c, "/credentials", nil)
	if err != nil {
		return "", err
	}
	for _, i := range all {
		if i.ID != id {
			continue
		}
		for _, s := range i.Shared {
			if s.Role == "credential:owner" {
				return s.ID, nil
			}
		}
	}
	return "", fmt.Errorf("n8n does not report which project owns credential %s", id)
}
