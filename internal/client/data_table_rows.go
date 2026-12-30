package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

func rowsPath(tableID string) string { return dataTablePath(tableID) + "/rows" }

type rowFilter struct {
	Type    string         `json:"type"`
	Filters []rowCondition `json:"filters"`
}

type rowCondition struct {
	ColumnName string `json:"columnName"`
	Condition  string `json:"condition"`
	Value      any    `json:"value"`
}

func rowByID(id int64) rowFilter {
	return rowFilter{Type: "and", Filters: []rowCondition{{ColumnName: "id", Condition: "eq", Value: id}}}
}

func rowQuery(id int64) (url.Values, error) {
	filter, err := json.Marshal(rowByID(id))
	return url.Values{"filter": {string(filter)}}, err
}

// oneRow turns an empty result into a 404, because n8n answers 200 for rows
// that do not exist.
func oneRow(rows []map[string]any, method, path string, id int64) (map[string]any, error) {
	if len(rows) == 0 {
		return nil, &APIError{StatusCode: http.StatusNotFound, Method: method, Path: path, Message: fmt.Sprintf("the table has no row %d", id)}
	}
	return rows[0], nil
}

// InsertRow returns the new row, including its "id" and "createdAt".
func (c *Client) InsertRow(ctx context.Context, tableID string, values map[string]any) (map[string]any, error) {
	in := map[string]any{"data": []map[string]any{values}, "returnType": "all"}
	var out []map[string]any
	path := rowsPath(tableID)
	if err := c.do(ctx, request{method: http.MethodPost, path: path, in: in, out: &out, idempotent: true}); err != nil {
		return nil, err
	}
	if len(out) != 1 {
		return nil, fmt.Errorf("POST %s: n8n returned %d rows instead of the new one", path, len(out))
	}
	return out[0], nil
}

func (c *Client) GetRow(ctx context.Context, tableID string, id int64) (map[string]any, error) {
	q, err := rowQuery(id)
	if err != nil {
		return nil, err
	}
	var page struct {
		Data []map[string]any `json:"data"`
	}
	path := rowsPath(tableID)
	if err := c.do(ctx, request{method: http.MethodGet, path: path, query: q, out: &page}); err != nil {
		return nil, err
	}
	return oneRow(page.Data, http.MethodGet, path, id)
}

// UpdateRow changes the given columns; nil clears one. n8n refuses empty values.
func (c *Client) UpdateRow(ctx context.Context, tableID string, id int64, values map[string]any) error {
	in := map[string]any{"filter": rowByID(id), "data": values, "returnData": true}
	var out []map[string]any
	path := rowsPath(tableID) + "/update"
	if err := c.do(ctx, request{method: http.MethodPatch, path: path, in: in, out: &out}); err != nil {
		return err
	}
	_, err := oneRow(out, http.MethodPatch, path, id)
	return err
}

// DeleteRow succeeds when the row does not exist.
func (c *Client) DeleteRow(ctx context.Context, tableID string, id int64) error {
	q, err := rowQuery(id)
	if err != nil {
		return err
	}
	return c.do(ctx, request{method: http.MethodDelete, path: rowsPath(tableID) + "/delete", query: q})
}
