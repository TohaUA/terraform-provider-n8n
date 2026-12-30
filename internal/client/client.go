// Package client is a small client for the licence-free part of n8n's public API.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	apiPath               = "/api/v1"
	defaultTimeout        = 30 * time.Second
	defaultMaxRetries     = 4
	defaultRetryBaseDelay = 500 * time.Millisecond
	maxRetryDelay         = 30 * time.Second
	// defaultInProgressLimit covers the slowest thing n8n does before it
	// answers a POST, installing a package.
	defaultInProgressLimit = 5 * time.Minute
	// inProgressDelay is the backoff step used while waiting for that, 2 s by default.
	inProgressDelay = 2
	pageSize        = 250
)

type Config struct {
	BaseURL            string
	APIKey             string
	UserAgent          string
	InsecureSkipVerify bool
	// Zero values select the defaults.
	MaxRetries     int
	RetryBaseDelay time.Duration
	Timeout        time.Duration
}

type Client struct {
	baseURL         string
	apiKey          string
	userAgent       string
	maxRetries      int
	baseDelay       time.Duration
	inProgressLimit time.Duration
	timeout         time.Duration
	http            *http.Client
}

func New(cfg Config) (*Client, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("the n8n API key is empty")
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the n8n base URL must look like https://n8n.example.com, got %q", cfg.BaseURL)
	}
	base := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), apiPath)

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.InsecureSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opt-in for self-signed instances
	}
	c := &Client{
		baseURL:    u.Scheme + "://" + u.Host + base + apiPath,
		apiKey:     cfg.APIKey,
		userAgent:  cfg.UserAgent,
		maxRetries: cfg.MaxRetries,
		baseDelay:  cfg.RetryBaseDelay,
		timeout:    cfg.Timeout,
		http: &http.Client{
			Transport: transport,
			// Go forwards custom headers across hosts, which would hand the
			// API key to wherever a redirect points.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if c.maxRetries == 0 {
		c.maxRetries = defaultMaxRetries
	}
	if c.baseDelay == 0 {
		c.baseDelay = defaultRetryBaseDelay
	}
	if c.timeout == 0 {
		c.timeout = defaultTimeout
	}
	c.inProgressLimit = defaultInProgressLimit
	return c, nil
}

type request struct {
	method string
	path   string
	query  url.Values
	in     any
	out    any
	// idempotent marks a POST whose endpoint accepts an Idempotency-Key.
	idempotent bool
	timeout    time.Duration
}

func (c *Client) do(ctx context.Context, r request) error {
	var body []byte
	if r.in != nil {
		var err error
		if body, err = json.Marshal(r.in); err != nil {
			return fmt.Errorf("encoding the request for %s %s: %w", r.method, r.path, err)
		}
	}
	key := ""
	if r.idempotent {
		key = rand.Text()
	}
	repeatable := r.method != http.MethodPost || r.idempotent

	start := time.Now()
	for attempt := 0; ; attempt++ {
		res, err := c.attempt(ctx, r, body, key)
		if ctx.Err() != nil {
			return fmt.Errorf("%s %s: %w", r.method, r.path, ctx.Err())
		}
		if err == nil && res.status >= 200 && res.status < 300 {
			if r.out == nil || len(res.body) == 0 {
				return nil
			}
			dec := json.NewDecoder(bytes.NewReader(res.body))
			dec.UseNumber()
			if err := dec.Decode(r.out); err != nil {
				return fmt.Errorf("decoding the answer to %s %s: %w", r.method, r.path, err)
			}
			return nil
		}

		retry := repeatable
		if err == nil {
			err = newAPIError(r.method, r.path, res.status, res.body)
			switch res.status {
			case http.StatusTooManyRequests:
				retry = true
			case http.StatusConflict:
				retry = r.idempotent && attempt > 0
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			default:
				retry = false
			}
		} else {
			err = fmt.Errorf("%s %s: %w", r.method, r.path, err)
		}
		// n8n is still busy with the first try. Giving up now would lose track
		// of whatever it is creating.
		if r.idempotent && attempt > 0 && isInProgress(err) && time.Since(start) < c.inProgressLimit {
			attempt--
			if waitErr := sleep(ctx, c.delay(inProgressDelay, res.retryAfter)); waitErr != nil {
				return fmt.Errorf("%s %s: %w", r.method, r.path, waitErr)
			}
			continue
		}
		if !retry || attempt >= c.maxRetries {
			return err
		}
		if waitErr := sleep(ctx, c.delay(attempt, res.retryAfter)); waitErr != nil {
			return fmt.Errorf("%s %s: %w", r.method, r.path, waitErr)
		}
	}
}

type response struct {
	status     int
	body       []byte
	retryAfter string
}

func (c *Client) attempt(ctx context.Context, r request, body []byte, idempotencyKey string) (response, error) {
	timeout := c.timeout
	if r.timeout > 0 {
		timeout = r.timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	target := c.baseURL + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, bytes.NewReader(body))
	if err != nil {
		return response{}, err
	}
	req.Header.Set("X-N8N-API-KEY", c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if r.in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return response{}, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return response{}, err
	}
	return response{status: res.StatusCode, body: b, retryAfter: res.Header.Get("Retry-After")}, nil
}

func (c *Client) delay(attempt int, retryAfter string) time.Duration {
	if s, err := strconv.Atoi(retryAfter); err == nil && s >= 0 {
		return min(time.Duration(s)*time.Second, maxRetryDelay)
	}
	return min(c.baseDelay<<attempt, maxRetryDelay)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func listAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	return listUpTo[T](ctx, c, path, query, 0)
}

// listUpTo stops after limit objects. A limit of 0 means all of them.
func listUpTo[T any](ctx context.Context, c *Client, path string, query url.Values, limit int) ([]T, error) {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	q.Set("limit", strconv.Itoa(pageSize))
	if limit > 0 && limit < pageSize {
		q.Set("limit", strconv.Itoa(limit))
	}
	var all []T
	for {
		var page struct {
			Data       []T    `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.do(ctx, request{method: http.MethodGet, path: path, query: q, out: &page}); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if limit > 0 && len(all) >= limit {
			return all[:limit], nil
		}
		if page.NextCursor == "" {
			return all, nil
		}
		q.Set("cursor", page.NextCursor)
	}
}
