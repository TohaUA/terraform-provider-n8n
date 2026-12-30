package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

type Workflow struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Description     string         `json:"description"`
	VersionID       string         `json:"versionId"`
	ActiveVersionID string         `json:"activeVersionId"`
	IsArchived      bool           `json:"isArchived"`
	Nodes           []any          `json:"nodes"`
	Connections     map[string]any `json:"connections"`
	Settings        map[string]any `json:"settings"`
	NodeGroups      []any          `json:"nodeGroups"`
	PinData         map[string]any `json:"pinData"`
	Tags            []Tag          `json:"tags"`
	ParentFolder    *FolderRef     `json:"parentFolder"`
	Shared          []struct {
		Role      string `json:"role"`
		ProjectID string `json:"projectId"`
	} `json:"shared"`
}

type FolderRef struct {
	ID string `json:"id"`
}

// ProjectID returns the project that owns the workflow.
func (w *Workflow) ProjectID() string {
	for _, s := range w.Shared {
		if s.Role == "workflow:owner" {
			return s.ProjectID
		}
	}
	return ""
}

type PublicationStatus struct {
	Status       string `json:"status"`
	ErrorMessage string `json:"errorMessage"`
}

func workflowPath(id, suffix string) string {
	return "/workflows/" + url.PathEscape(id) + suffix
}

// CreateWorkflow returns the new workflow's ID. n8n rejects unknown and
// read-only keys in body.
func (c *Client) CreateWorkflow(ctx context.Context, body map[string]any) (string, error) {
	var out Workflow
	err := c.do(ctx, request{method: http.MethodPost, path: "/workflows", in: body, out: &out, idempotent: true})
	return out.ID, err
}

func (c *Client) GetWorkflow(ctx context.Context, id string) (*Workflow, error) {
	var out Workflow
	err := c.do(ctx, request{method: http.MethodGet, path: workflowPath(id, ""), out: &out})
	return &out, err
}

// UpdateWorkflow replaces the workflow. With publish set, a live workflow goes
// live with the new content; otherwise the content is saved as a draft.
func (c *Client) UpdateWorkflow(ctx context.Context, id string, body map[string]any, publish bool) error {
	q := url.Values{"publishIfActive": {strconv.FormatBool(publish)}}
	return c.do(ctx, request{method: http.MethodPut, path: workflowPath(id, ""), query: q, in: body})
}

func (c *Client) DeleteWorkflow(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: workflowPath(id, "")})
}

func (c *Client) PublishWorkflow(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: workflowPath(id, "/publish"), in: struct{}{}})
}

func (c *Client) UnpublishWorkflow(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: workflowPath(id, "/unpublish")})
}

func (c *Client) ArchiveWorkflow(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: workflowPath(id, "/archive")})
}

func (c *Client) UnarchiveWorkflow(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodPost, path: workflowPath(id, "/unarchive")})
}

func (c *Client) TransferWorkflow(ctx context.Context, id, projectID string) error {
	return c.do(ctx, request{method: http.MethodPut, path: workflowPath(id, "/transfer"), in: map[string]string{"destinationProjectId": projectID}})
}

func (c *Client) SetWorkflowTags(ctx context.Context, id string, tagIDs []string) error {
	in := make([]map[string]string, 0, len(tagIDs))
	for _, t := range tagIDs {
		in = append(in, map[string]string{"id": t})
	}
	return c.do(ctx, request{method: http.MethodPut, path: workflowPath(id, "/tags"), in: in})
}

func (c *Client) WorkflowPublicationStatus(ctx context.Context, id string) (*PublicationStatus, error) {
	var out PublicationStatus
	err := c.do(ctx, request{method: http.MethodGet, path: workflowPath(id, "/publication-status"), out: &out})
	return &out, err
}
