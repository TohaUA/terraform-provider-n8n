package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// packageTimeout is long because n8n downloads the package from npm before it
// answers, and changes packages one at a time.
const packageTimeout = 5 * time.Minute

const packagesPath = "/community-packages"

type CommunityPackage struct {
	PackageName      string `json:"packageName"`
	InstalledVersion string `json:"installedVersion"`
	FailedLoading    bool   `json:"failedLoading"`
}

func (c *Client) InstallPackage(ctx context.Context, name, version string) error {
	in := map[string]string{"name": name, "version": version}
	return c.do(ctx, request{method: http.MethodPost, path: packagesPath, in: in, idempotent: true, timeout: packageTimeout})
}

// GetPackage searches the list, because n8n has no endpoint for one package. The
// list can be slow: with unverified packages allowed, n8n asks npm for updates.
func (c *Client) GetPackage(ctx context.Context, name string) (*CommunityPackage, error) {
	var all []CommunityPackage
	if err := c.do(ctx, request{method: http.MethodGet, path: packagesPath, out: &all, timeout: packageTimeout}); err != nil {
		if IsNotFound(err) {
			// Not wrapped, so that a missing endpoint does not pass for a missing package.
			return nil, fmt.Errorf("this n8n instance does not offer community packages: %s", err.Error())
		}
		return nil, err
	}
	for i := range all {
		if all[i].PackageName == name {
			return &all[i], nil
		}
	}
	return nil, &APIError{StatusCode: http.StatusNotFound, Method: http.MethodGet, Path: packagesPath, Message: "package " + name + " is not installed"}
}

// UpdatePackage installs another version, newer or older, over the current one.
func (c *Client) UpdatePackage(ctx context.Context, name, version string) error {
	in := map[string]string{"version": version}
	return c.do(ctx, request{method: http.MethodPatch, path: packagesPath + "/" + url.PathEscape(name), in: in, timeout: packageTimeout})
}

func (c *Client) UninstallPackage(ctx context.Context, name string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: packagesPath + "/" + url.PathEscape(name), timeout: packageTimeout})
}
