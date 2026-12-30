package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// PersonalProject is n8n's alias for the personal project of the key's owner.
const PersonalProject = "personal"

// rootFolder as a parent moves a folder to the top level. n8n accepts "" too,
// but ignores it, and refuses null.
const rootFolder = "0"

type Folder struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ParentFolderID  string `json:"parentFolderId"`
	TotalSubFolders int    `json:"totalSubFolders"`
	TotalWorkflows  int    `json:"totalWorkflows"`
}

func folderPath(projectID, id string) string {
	p := "/projects/" + url.PathEscape(projectID) + "/folders"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

func (c *Client) CreateFolder(ctx context.Context, projectID, name, parentID string) (*Folder, error) {
	in := map[string]string{"name": name}
	if parentID != "" {
		in["parentFolderId"] = parentID
	}
	var out Folder
	err := c.do(ctx, request{method: http.MethodPost, path: folderPath(projectID, ""), in: in, out: &out, idempotent: true})
	return &out, err
}

func (c *Client) GetFolder(ctx context.Context, projectID, id string) (*Folder, error) {
	var out Folder
	err := c.do(ctx, request{method: http.MethodGet, path: folderPath(projectID, id), out: &out})
	return &out, err
}

// UpdateFolder renames and moves a folder. An empty parentID means the top level.
func (c *Client) UpdateFolder(ctx context.Context, projectID, id, name, parentID string) error {
	if parentID == "" {
		parentID = rootFolder
	}
	return c.do(ctx, request{method: http.MethodPatch, path: folderPath(projectID, id), in: map[string]string{"name": name, "parentFolderId": parentID}})
}

func (c *Client) DeleteFolder(ctx context.Context, projectID, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: folderPath(projectID, id)})
}

// FolderProjectID resolves the real project ID behind PersonalProject.
func (c *Client) FolderProjectID(ctx context.Context, projectID string, f *Folder) (string, error) {
	folders, err := c.ListFolders(ctx, projectID, f.Name)
	if err != nil {
		return "", err
	}
	for _, i := range folders {
		project, _ := i["homeProject"].(map[string]any)
		if id, _ := project["id"].(string); i["id"] == f.ID && id != "" {
			return id, nil
		}
	}
	return "", fmt.Errorf("n8n does not report which project owns folder %s", f.ID)
}
