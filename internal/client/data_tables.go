package client

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
)

type DataTable struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	ProjectID string            `json:"projectId"`
	Columns   []DataTableColumn `json:"columns"`
}

type DataTableColumn struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Index int    `json:"index"`
}

type DataTableCreate struct {
	Name      string              `json:"name"`
	Columns   []DataTableColumnIn `json:"columns"`
	ProjectID string              `json:"projectId,omitempty"`
}

type DataTableColumnIn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func dataTablePath(id string) string { return "/data-tables/" + url.PathEscape(id) }

func columnPath(tableID, columnID string) string {
	return dataTablePath(tableID) + "/columns/" + url.PathEscape(columnID)
}

func (c *Client) CreateDataTable(ctx context.Context, in DataTableCreate) (*DataTable, error) {
	if in.Columns == nil {
		in.Columns = []DataTableColumnIn{}
	}
	var out DataTable
	err := c.do(ctx, request{method: http.MethodPost, path: "/data-tables", in: in, out: &out, idempotent: true})
	sortColumns(&out)
	return &out, err
}

func (c *Client) GetDataTable(ctx context.Context, id string) (*DataTable, error) {
	var out DataTable
	err := c.do(ctx, request{method: http.MethodGet, path: dataTablePath(id), out: &out})
	sortColumns(&out)
	return &out, err
}

// sortColumns is needed because n8n returns the columns in no particular order.
func sortColumns(t *DataTable) {
	slices.SortFunc(t.Columns, func(a, b DataTableColumn) int { return cmp.Compare(a.Index, b.Index) })
}

// RenameDataTable must not be called with the current name: n8n answers that
// with a conflict.
func (c *Client) RenameDataTable(ctx context.Context, id, name string) error {
	err := c.do(ctx, request{method: http.MethodPatch, path: dataTablePath(id), in: map[string]string{"name": name}})
	if !IsConflict(err) {
		return err
	}
	// After a lost answer the repeated request conflicts with its own success.
	if t, getErr := c.GetDataTable(ctx, id); getErr == nil && t.Name == name {
		return nil
	}
	return err
}

func (c *Client) DeleteDataTable(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: dataTablePath(id)})
}

// AddColumn shifts the columns from index onwards to the right.
func (c *Client) AddColumn(ctx context.Context, tableID, name, typ string, index int) error {
	in := map[string]any{"name": name, "type": typ, "index": index}
	return c.do(ctx, request{method: http.MethodPost, path: dataTablePath(tableID) + "/columns", in: in, idempotent: true})
}

func (c *Client) MoveColumn(ctx context.Context, tableID, columnID string, index int) error {
	return c.do(ctx, request{method: http.MethodPatch, path: columnPath(tableID, columnID), in: map[string]int{"index": index}})
}

// DeleteColumn also deletes the column's data.
func (c *Client) DeleteColumn(ctx context.Context, tableID, columnID string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: columnPath(tableID, columnID)})
}
