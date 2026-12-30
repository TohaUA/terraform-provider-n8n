package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// The functions here serve data sources, which only pass on what n8n returns.

func segmentPath(segments []string) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteString("/" + url.PathEscape(s))
	}
	return b.String()
}

// GetAny returns the decoded answer. Numbers are json.Number.
func (c *Client) GetAny(ctx context.Context, query url.Values, segments ...string) (any, error) {
	var out any
	err := c.do(ctx, request{method: http.MethodGet, path: segmentPath(segments), query: query, out: &out})
	return out, err
}

// ListObjects returns at most limit objects, or all of them if limit is 0.
func (c *Client) ListObjects(ctx context.Context, limit int, query url.Values, segments ...string) ([]map[string]any, error) {
	return listUpTo[map[string]any](ctx, c, segmentPath(segments), query, limit)
}

// CanFilterByName reports whether n8n finds this name. It searches with LIKE, and
// PostgreSQL takes a backslash there for an escape character.
func CanFilterByName(name string) bool { return name != "" && !strings.Contains(name, `\`) }

// ListFolders returns the folders of a project. The name only narrows them down:
// n8n also finds longer names.
func (c *Client) ListFolders(ctx context.Context, projectID, name string) ([]map[string]any, error) {
	const take = 100
	q := url.Values{"take": {strconv.Itoa(take)}}
	if CanFilterByName(name) {
		filter, err := json.Marshal(map[string]string{"name": name})
		if err != nil {
			return nil, err
		}
		q.Set("filter", string(filter))
	}
	var all []map[string]any
	for {
		var page struct {
			Data []map[string]any `json:"data"`
		}
		q.Set("skip", strconv.Itoa(len(all)))
		if err := c.do(ctx, request{method: http.MethodGet, path: folderPath(projectID, ""), query: q, out: &page}); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if len(page.Data) < take {
			return all, nil
		}
	}
}

// SecurityAudit returns the reports by their title. Empty categories mean all,
// and 0 days mean n8n's default.
func (c *Client) SecurityAudit(ctx context.Context, categories []string, abandonedDays int64) (map[string]any, error) {
	options := map[string]any{}
	if len(categories) > 0 {
		options["categories"] = categories
	}
	if abandonedDays > 0 {
		options["daysAbandonedWorkflow"] = abandonedDays
	}
	var out any
	in := map[string]any{"additionalOptions": options}
	if err := c.do(ctx, request{method: http.MethodPost, path: "/audit", in: in, out: &out}); err != nil {
		return nil, err
	}
	// Without a finding n8n returns an empty list instead of an object.
	report, _ := out.(map[string]any)
	if report == nil {
		report = map[string]any{}
	}
	return report, nil
}
