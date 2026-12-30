package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"sync"
	"testing"
)

// interceptingProxy stands between the provider and the real n8n and returns
// the provider block to use it. Intercept returns true for requests that it
// answered itself; all others are forwarded.
func interceptingProxy(t *testing.T, intercept func(http.ResponseWriter, *http.Request) bool) string {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test")
	}
	testAccPreCheck(t)
	target, err := url.Parse(os.Getenv("N8N_BASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !intercept(w, r) {
			proxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return fmt.Sprintf("provider \"n8n\" { base_url = %q }\n", srv.URL)
}

// recordingProxy keeps the bodies of requests with the method.
func recordingProxy(t *testing.T, method string) (string, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	provider := interceptingProxy(t, func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == method {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			mu.Lock()
			bodies = append(bodies, m)
			mu.Unlock()
		}
		return false
	})
	return provider, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), bodies...)
	}
}
