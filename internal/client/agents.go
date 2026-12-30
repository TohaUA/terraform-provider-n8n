package client

import (
	"context"
	"net/http"
	"net/url"
)

type Agent struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	ProjectID       string         `json:"projectId"`
	AvailableInMCP  bool           `json:"availableInMCP"`
	IsArchived      bool           `json:"isArchived"`
	VersionID       string         `json:"versionId"`
	ActiveVersionID string         `json:"activeVersionId"`
	Config          map[string]any `json:"config"`
	ConfigHash      string         `json:"configHash"`
	Tools           map[string]any `json:"tools"`
}

type AgentCreate struct {
	// Name wins over the name in Config.
	Name           string         `json:"name"`
	ProjectID      string         `json:"projectId,omitempty"`
	Config         map[string]any `json:"config"`
	Tools          map[string]any `json:"tools,omitempty"`
	AvailableInMCP *bool          `json:"availableInMCP,omitempty"`
}

func agentPath(id, suffix string) string {
	return "/agents/" + url.PathEscape(id) + suffix
}

// CreateAgent drops keys of the configuration that n8n does not know, and
// references to things that do not exist, without an error.
func (c *Client) CreateAgent(ctx context.Context, in AgentCreate) (*Agent, error) {
	var out Agent
	err := c.do(ctx, request{method: http.MethodPost, path: "/agents", in: in, out: &out, idempotent: true})
	return &out, err
}

func (c *Client) GetAgent(ctx context.Context, id string) (*Agent, error) {
	var out Agent
	err := c.do(ctx, request{method: http.MethodGet, path: agentPath(id, ""), out: &out})
	return &out, err
}

// UpdateAgent replaces the top-level keys that config has. n8n keeps the others.
// The answer is a conflict if baseHash is not the hash of the current configuration.
func (c *Client) UpdateAgent(ctx context.Context, id string, config map[string]any, baseHash string) (*Agent, error) {
	in := map[string]any{"config": config, "baseConfigHash": nil}
	// An agent without a configuration has no hash, and n8n insists on null then.
	if baseHash != "" {
		in["baseConfigHash"] = baseHash
	}
	var out Agent
	err := c.do(ctx, request{method: http.MethodPut, path: agentPath(id, ""), in: in, out: &out})
	return &out, err
}

// AgentVersion holds the skills as they were when it was published.
type AgentVersion struct {
	Config map[string]any        `json:"config"`
	Skills map[string]AgentSkill `json:"skills"`
}

type AgentSkill struct {
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	Instructions string           `json:"instructions"`
	References   []SkillReference `json:"references"`
}

func (c *Client) GetAgentVersion(ctx context.Context, id, versionID string) (*AgentVersion, error) {
	var out AgentVersion
	err := c.do(ctx, request{method: http.MethodGet, path: agentPath(id, "/versions/"+url.PathEscape(versionID)), out: &out})
	return &out, err
}

func (c *Client) PublishAgent(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: agentPath(id, "/publish"), in: struct{}{}})
}

func (c *Client) UnpublishAgent(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: agentPath(id, "/unpublish")})
}

func (c *Client) ArchiveAgent(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: agentPath(id, "/archive")})
}

func (c *Client) UnarchiveAgent(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: agentPath(id, "/unarchive")})
}

func (c *Client) DeleteAgent(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: agentPath(id, "")})
}
