package client

import (
	"context"
	"net/http"
	"net/url"
)

type SkillReference struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// IsBinary marks Content as base64. n8n refuses an explicit false.
	IsBinary bool `json:"isBinary,omitempty"`
}

// Skill is both what n8n returns and what it accepts. It rejects unknown keys,
// so only fields that it takes back have a place here.
type Skill struct {
	ID                   string           `json:"id,omitempty"`
	Name                 string           `json:"name"`
	Description          string           `json:"description"`
	Instructions         string           `json:"instructions"`
	References           []SkillReference `json:"references"`
	Scope                string           `json:"scope"`
	ProjectID            *string          `json:"projectId"`
	AvailableToAssistant bool             `json:"availableToAssistant"`
	AvailableToMCP       bool             `json:"availableToMCP"`
	Source               string           `json:"source,omitempty"`
	SkillHash            string           `json:"skillHash,omitempty"`
}

func skillPath(id string) string { return "/skills/" + url.PathEscape(id) }

func (c *Client) skill(ctx context.Context, r request) (*Skill, error) {
	var out Skill
	r.out = &out
	return &out, explainFeatureOff(c.do(ctx, r), "Skills")
}

func (c *Client) CreateSkill(ctx context.Context, s Skill) (*Skill, error) {
	return c.skill(ctx, request{method: http.MethodPost, path: "/skills", in: withReferences(s), idempotent: true})
}

func (c *Client) GetSkill(ctx context.Context, id string) (*Skill, error) {
	return c.skill(ctx, request{method: http.MethodGet, path: skillPath(id)})
}

// UpdateSkill replaces the skill if it still has the hash in s.
func (c *Client) UpdateSkill(ctx context.Context, id string, s Skill) (*Skill, error) {
	return c.skill(ctx, request{method: http.MethodPut, path: skillPath(id), in: withReferences(s)})
}

func (c *Client) DeleteSkill(ctx context.Context, id string) error {
	return explainFeatureOff(c.do(ctx, request{method: http.MethodDelete, path: skillPath(id)}), "Skills")
}

// withReferences prevents a null, which n8n refuses.
func withReferences(s Skill) Skill {
	if s.References == nil {
		s.References = []SkillReference{}
	}
	return s
}
