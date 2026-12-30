package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "test-key-123"

type recorded struct {
	method, path string
	query        url.Values
	header       http.Header
	body         string
}

type reply struct {
	status int
	header map[string]string
	body   string
}

// fakeAPI answers with the given replies in order, repeating the last one.
func fakeAPI(t *testing.T, replies ...reply) (*Client, func() []recorded) {
	t.Helper()
	var mu sync.Mutex
	var calls []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		n := len(calls)
		calls = append(calls, recorded{r.Method, r.URL.Path, r.URL.Query(), r.Header.Clone(), string(b)})
		mu.Unlock()
		rep := replies[min(n, len(replies)-1)]
		for k, v := range rep.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(rep.status)
		_, _ = io.WriteString(w, rep.body)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, APIKey: testKey, UserAgent: "ua/1", RetryBaseDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() []recorded {
		mu.Lock()
		defer mu.Unlock()
		return append([]recorded(nil), calls...)
	}
}

func TestNew_NormalisesBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://h":         "http://h/api/v1",
		"http://h/":        "http://h/api/v1",
		"http://h/api/v1":  "http://h/api/v1",
		"http://h/api/v1/": "http://h/api/v1",
		"http://h/n8n/":    "http://h/n8n/api/v1",
	} {
		c, err := New(Config{BaseURL: in, APIKey: "k"})
		if err != nil {
			t.Errorf("New(%q): %v", in, err)
			continue
		}
		if c.baseURL != want {
			t.Errorf("New(%q).baseURL = %q, want %q", in, c.baseURL, want)
		}
	}
	for _, in := range []string{"", "h:5678", "ftp://h", "http://"} {
		if _, err := New(Config{BaseURL: in, APIKey: "k"}); err == nil {
			t.Errorf("New(%q): want error", in)
		}
	}
	if _, err := New(Config{BaseURL: "http://h"}); err == nil {
		t.Error("New without API key: want error")
	}
}

func TestDo_SendsKeyAndUserAgent(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{}`})
	if err := c.do(context.Background(), request{method: http.MethodGet, path: "/tags"}); err != nil {
		t.Fatal(err)
	}
	h := calls()[0].header
	if h.Get("X-N8N-API-KEY") != testKey || h.Get("User-Agent") != "ua/1" {
		t.Errorf("headers = %v", h)
	}
	if calls()[0].path != "/api/v1/tags" {
		t.Errorf("path = %q", calls()[0].path)
	}
}

func TestDo_RetriesGetOn503And429(t *testing.T) {
	c, calls := fakeAPI(t,
		reply{status: 503},
		reply{status: 429, header: map[string]string{"Retry-After": "0"}},
		reply{status: 200, body: `{"id":"x"}`})
	var out struct{ ID string }
	if err := c.do(context.Background(), request{method: http.MethodGet, path: "/tags/x", out: &out}); err != nil {
		t.Fatal(err)
	}
	if out.ID != "x" || len(calls()) != 3 {
		t.Errorf("out = %+v, calls = %d", out, len(calls()))
	}
}

func TestDo_GivesUpAfterMaxRetries(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 503})
	if err := c.do(context.Background(), request{method: http.MethodGet, path: "/tags"}); err == nil {
		t.Fatal("want error")
	}
	if len(calls()) != 5 {
		t.Errorf("calls = %d, want 5", len(calls()))
	}
}

func TestDo_PostRetryReusesIdempotencyKeyAndBody(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 503}, reply{status: 201, body: `{}`})
	err := c.do(context.Background(), request{
		method: http.MethodPost, path: "/tags", in: map[string]string{"name": "a"}, idempotent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 2 {
		t.Fatalf("calls = %d, want 2", len(got))
	}
	k0, k1 := got[0].header.Get("Idempotency-Key"), got[1].header.Get("Idempotency-Key")
	if k0 == "" || k0 != k1 {
		t.Errorf("idempotency keys = %q, %q", k0, k1)
	}
	if got[1].body != `{"name":"a"}` {
		t.Errorf("retried body = %q", got[1].body)
	}
}

func TestDo_PostWithoutIdempotencyIsNotRetried(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 503})
	if err := c.do(context.Background(), request{method: http.MethodPost, path: "/x"}); err == nil {
		t.Fatal("want error")
	}
	if len(calls()) != 1 {
		t.Errorf("calls = %d, want 1", len(calls()))
	}
}

// A rate-limited request was never processed, so repeating it is always safe.
func TestDo_PostRateLimitedIsRetried(t *testing.T) {
	c, calls := fakeAPI(t,
		reply{status: 429, header: map[string]string{"Retry-After": "0"}},
		reply{status: 200, body: `{}`})
	if err := c.do(context.Background(), request{method: http.MethodPost, path: "/x"}); err != nil {
		t.Fatal(err)
	}
	if len(calls()) != 2 {
		t.Errorf("calls = %d, want 2", len(calls()))
	}
}

func TestDo_EndedContextStopsWaiting(t *testing.T) {
	c, _ := fakeAPI(t, reply{status: 429, header: map[string]string{"Retry-After": "20"}})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.do(ctx, request{method: http.MethodGet, path: "/tags"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("kept waiting after the context ended")
	}
}

func TestListAll_FollowsCursor(t *testing.T) {
	c, calls := fakeAPI(t,
		reply{status: 200, body: `{"data":[{"id":"1"}],"nextCursor":"c2"}`},
		reply{status: 200, body: `{"data":[{"id":"2"}],"nextCursor":null}`})
	got, err := listAll[struct{ ID string }](context.Background(), c, "/tags", url.Values{"a": {"b"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Errorf("got = %+v", got)
	}
	first, second := calls()[0].query, calls()[1].query
	if first.Get("limit") != "250" || first.Get("cursor") != "" || first.Get("a") != "b" {
		t.Errorf("first query = %v", first)
	}
	if second.Get("limit") != "250" || second.Get("cursor") != "c2" || second.Get("a") != "b" {
		t.Errorf("second query = %v", second)
	}
}

func TestErrors(t *testing.T) {
	call := func(r reply) error {
		c, _ := fakeAPI(t, r)
		return c.do(context.Background(), request{method: http.MethodDelete, path: "/x"})
	}
	if err := call(reply{status: 404, body: `{"message":"Not Found"}`}); !IsNotFound(err) || IsConflict(err) {
		t.Errorf("404: %v", err)
	}
	if err := call(reply{status: 409, body: `{"message":"Tag already exists"}`}); !IsConflict(err) || !strings.Contains(err.Error(), "Tag already exists") {
		t.Errorf("409: %v", err)
	}
	unlicensed := call(reply{status: 403, body: `{"message":"Your license does not allow for feat:folders. To enable feat:folders, please upgrade to a license that supports this feature."}`})
	if f, ok := UnlicensedFeature(unlicensed); !ok || f != "feat:folders" {
		t.Errorf("403: feature = %q, %v", f, ok)
	}
	if _, ok := UnlicensedFeature(call(reply{status: 403, body: `{"message":"Forbidden"}`})); ok {
		t.Error("plain 403 reported as unlicensed")
	}
	err := call(reply{status: 500, body: "<html>oops</html>"})
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "DELETE /x") {
		t.Fatalf("500: %v", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Error("error text contains the API key")
	}
	if IsNotFound(nil) || IsConflict(nil) {
		t.Error("nil error classified")
	}
}

// n8n answers 409 when a repeated key arrives while the first request runs.
func TestDo_ConflictOnIdempotentRetryWaits(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 503}, reply{status: 409}, reply{status: 201, body: `{}`})
	if err := c.do(context.Background(), request{method: http.MethodPost, path: "/tags", idempotent: true}); err != nil {
		t.Fatal(err)
	}
	if len(calls()) != 3 {
		t.Errorf("calls = %d, want 3", len(calls()))
	}
}

func TestDo_ConflictOnFirstAttemptFailsAtOnce(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 409})
	if err := c.do(context.Background(), request{method: http.MethodPost, path: "/tags", idempotent: true}); !IsConflict(err) {
		t.Fatalf("err = %v", err)
	}
	if len(calls()) != 1 {
		t.Errorf("calls = %d, want 1", len(calls()))
	}
}

func TestDelay_LimitsRetryAfter(t *testing.T) {
	c := &Client{baseDelay: time.Second}
	for header, want := range map[string]time.Duration{"2": 2 * time.Second, "3600": 30 * time.Second, "": time.Second} {
		if got := c.delay(0, header); got != want {
			t.Errorf("Retry-After %q: waits %s, want %s", header, got, want)
		}
	}
}

// n8n may still work on a request that a proxy or the client gave up on. It
// answers the repeated request with this conflict until the first one is done.
func TestDo_WaitsWhileTheFirstRequestIsInProgress(t *testing.T) {
	replies := []reply{{status: 504}}
	for range 12 {
		replies = append(replies, reply{status: 409, body: `{"message":"A request with this Idempotency-Key is already in progress"}`})
	}
	replies = append(replies, reply{status: 201, body: `{"id":"T"}`})
	c, calls := fakeAPI(t, replies...)
	got, err := c.CreateDataTable(context.Background(), DataTableCreate{Name: "n"})
	if err != nil || got.ID != "T" {
		t.Fatalf("got %+v, %v", got, err)
	}
	keys := map[string]bool{}
	for _, call := range calls() {
		keys[call.header.Get("Idempotency-Key")] = true
	}
	if len(calls()) != 14 || len(keys) != 1 {
		t.Errorf("%d calls with %d keys, want 14 with 1", len(calls()), len(keys))
	}
}

func TestDo_StopsWaitingForARequestThatNeverEnds(t *testing.T) {
	c, _ := fakeAPI(t, reply{status: 504}, reply{status: 409, body: `{"message":"A request with this Idempotency-Key is already in progress"}`})
	c.inProgressLimit = 50 * time.Millisecond
	if _, err := c.CreateDataTable(context.Background(), DataTableCreate{Name: "n"}); !IsConflict(err) {
		t.Errorf("err = %v, want the conflict", err)
	}
}
