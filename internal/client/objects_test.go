package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// pagedServer has 600 objects. It knows no cursor other than an offset.
func pagedServer(t *testing.T) (*Client, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		queries = append(queries, r.URL.RawQuery)
		size, _ := strconv.Atoi(q.Get("limit") + q.Get("take"))
		from, _ := strconv.Atoi(q.Get("cursor") + q.Get("skip"))
		to := min(from+size, 600)
		var items []string
		for i := from; i < to; i++ {
			items = append(items, fmt.Sprintf(`{"id":"%d"}`, i))
		}
		next := "null"
		if to < 600 {
			next = fmt.Sprintf(`"%d"`, to)
		}
		_, _ = fmt.Fprintf(w, `{"data":[%s],"nextCursor":%s}`, strings.Join(items, ","), next)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	return c, &queries
}

func TestListObjects(t *testing.T) {
	for limit, want := range map[int]struct{ objects, requests int }{0: {600, 3}, 1: {1, 1}, 250: {250, 1}, 300: {300, 2}, 900: {600, 3}} {
		c, queries := pagedServer(t)
		got, err := c.ListObjects(context.Background(), limit, nil, "executions")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != want.objects || len(*queries) != want.requests || got[len(got)-1]["id"] != strconv.Itoa(want.objects-1) {
			t.Errorf("limit %d: %d objects in %v", limit, len(got), *queries)
		}
	}
}

func TestListFolders(t *testing.T) {
	c, queries := pagedServer(t)
	got, err := c.ListFolders(context.Background(), "P", "")
	// The last full page does not tell that nothing follows.
	if err != nil || len(got) != 600 || len(*queries) != 7 {
		t.Errorf("%d folders in %v, err = %v", len(got), *queries, err)
	}
}
