package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPackageChanges_OutlastTheDefaultTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, APIKey: testKey, Timeout: 50 * time.Millisecond, MaxRetries: 1, RetryBaseDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"install":   func() error { return c.InstallPackage(ctx, "n8n-nodes-a", "1.0.0") },
		"update":    func() error { return c.UpdatePackage(ctx, "n8n-nodes-a", "1.0.1") },
		"uninstall": func() error { return c.UninstallPackage(ctx, "n8n-nodes-a") },
	} {
		if err := call(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPackageChanges_Requests(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{}`})
	ctx := context.Background()
	if err := c.InstallPackage(ctx, "@a/n8n-nodes-b", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdatePackage(ctx, "@a/n8n-nodes-b", "1.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := c.UninstallPackage(ctx, "@a/n8n-nodes-b"); err != nil {
		t.Fatal(err)
	}
	want := []recorded{
		{method: "POST", path: "/api/v1/community-packages", body: `{"name":"@a/n8n-nodes-b","version":"1.0.0"}`},
		{method: "PATCH", path: "/api/v1/community-packages/@a/n8n-nodes-b", body: `{"version":"1.0.1"}`},
		{method: "DELETE", path: "/api/v1/community-packages/@a/n8n-nodes-b"},
	}
	for i, got := range calls() {
		if got.method != want[i].method || got.path != want[i].path || got.body != want[i].body {
			t.Errorf("call %d = %s %s %s, want %s %s %s", i, got.method, got.path, got.body, want[i].method, want[i].path, want[i].body)
		}
	}
	if calls()[0].header.Get("Idempotency-Key") == "" {
		t.Error("the install has no Idempotency-Key")
	}
}

func TestPackageChanges_EscapeTheScope(t *testing.T) {
	var uri string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uri = r.RequestURI
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, APIKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.UninstallPackage(context.Background(), "@a/n8n-nodes-b"); err != nil {
		t.Fatal(err)
	}
	if uri != "/api/v1/community-packages/@a%2Fn8n-nodes-b" {
		t.Errorf("uri = %s", uri)
	}
}

func TestGetPackage(t *testing.T) {
	c, _ := fakeAPI(t, reply{status: 200, body: `[
		{"packageName":"n8n-nodes-a","installedVersion":"1.0.0"},
		{"packageName":"n8n-nodes-b","installedVersion":"2.0.0","failedLoading":true}]`})
	p, err := c.GetPackage(context.Background(), "n8n-nodes-b")
	if err != nil || p.InstalledVersion != "2.0.0" || !p.FailedLoading {
		t.Errorf("got %+v, %v", p, err)
	}
	if _, err := c.GetPackage(context.Background(), "n8n-nodes-c"); !IsNotFound(err) {
		t.Errorf("absent package: err = %v, want not found", err)
	}
}

// A 404 for the whole list says nothing about one package. Taken for "not
// installed", it would drop every package from the state.
func TestGetPackage_MissingEndpointIsNotAMissingPackage(t *testing.T) {
	c, _ := fakeAPI(t, reply{status: 404, body: `{"message":"not found"}`})
	if _, err := c.GetPackage(context.Background(), "n8n-nodes-a"); err == nil || IsNotFound(err) {
		t.Errorf("err = %v, want an error other than not found", err)
	}
}
