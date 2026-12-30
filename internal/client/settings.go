package client

import (
	"context"
	"maps"
	"net/http"
)

// SettingsArea is a group of instance-wide settings that is read and replaced
// as a whole.
type SettingsArea string

const (
	SettingsOtel       SettingsArea = "otel"
	SettingsRateLimits SettingsArea = "rate-limits"
)

const envManagedKey = "envManagedFields" // secret-scan: allow

// Settings maps field names to values. It is not a struct, because an update
// replaces everything: a field that a newer n8n added would silently go back to
// its default if it got lost here.
type Settings map[string]any

// EnvManagedFields names the fields that environment variables fix. n8n
// reports them for the rate limits only.
func (s Settings) EnvManagedFields() []string {
	list, _ := s[envManagedKey].([]any)
	var names []string
	for _, v := range list {
		if name, ok := v.(string); ok {
			names = append(names, name)
		}
	}
	return names
}

func (c *Client) GetSettings(ctx context.Context, area SettingsArea) (Settings, error) {
	var out Settings
	err := c.do(ctx, request{method: http.MethodGet, path: "/settings/" + string(area), out: &out})
	return out, err
}

func (c *Client) UpdateSettings(ctx context.Context, area SettingsArea, s Settings) (Settings, error) {
	in := maps.Clone(s)
	delete(in, envManagedKey)
	var out Settings
	err := c.do(ctx, request{method: http.MethodPut, path: "/settings/" + string(area), in: in, out: &out})
	return out, err
}
