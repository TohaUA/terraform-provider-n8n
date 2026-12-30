package client

import (
	"context"
	"net/http"
	"net/url"
)

type Tag struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

func (c *Client) CreateTag(ctx context.Context, name string) (*Tag, error) {
	var out Tag
	err := c.do(ctx, request{method: http.MethodPost, path: "/tags", in: Tag{Name: name}, out: &out, idempotent: true})
	return &out, err
}

func (c *Client) GetTag(ctx context.Context, id string) (*Tag, error) {
	var out Tag
	err := c.do(ctx, request{method: http.MethodGet, path: "/tags/" + url.PathEscape(id), out: &out})
	return &out, err
}

func (c *Client) UpdateTag(ctx context.Context, id, name string) (*Tag, error) {
	var out Tag
	err := c.do(ctx, request{method: http.MethodPut, path: "/tags/" + url.PathEscape(id), in: Tag{Name: name}, out: &out})
	return &out, err
}

func (c *Client) DeleteTag(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/tags/" + url.PathEscape(id)})
}
