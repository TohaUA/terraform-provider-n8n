package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// APIError is a non-2xx answer from n8n.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s: n8n answered %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

const maxMessageLength = 500

func newAPIError(method, path string, status int, body []byte) *APIError {
	var parsed struct {
		Message string `json:"message"`
	}
	msg := ""
	if json.Unmarshal(body, &parsed) == nil {
		msg = parsed.Message
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	if len(msg) > maxMessageLength {
		msg = strings.ToValidUTF8(msg[:maxMessageLength], "") + "..."
	}
	return &APIError{StatusCode: status, Method: method, Path: path, Message: msg}
}

func hasStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}

func IsNotFound(err error) bool { return hasStatus(err, http.StatusNotFound) }

func IsConflict(err error) bool { return hasStatus(err, http.StatusConflict) }

func IsUnauthorized(err error) bool { return hasStatus(err, http.StatusUnauthorized) }

func IsForbidden(err error) bool { return hasStatus(err, http.StatusForbidden) }

var unlicensedPattern = regexp.MustCompile(`license does not allow for (feat:[A-Za-z0-9:]+)`)

// UnlicensedFeature returns the feature flag n8n names when it refuses a
// request for lack of a licence. n8n uses 403 for missing scopes too, so the
// message is the only way to tell the two apart.
func UnlicensedFeature(err error) (string, bool) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		return "", false
	}
	m := unlicensedPattern.FindStringSubmatch(apiErr.Message)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// isInProgress recognises the answer to a repeated request whose first try has
// not finished. Only the text tells it from other conflicts.
func isInProgress(err error) bool {
	return IsConflict(err) && strings.Contains(err.Error(), "already in progress")
}

// explainFeatureOff keeps callers from taking a feature that is switched off, or
// missing in an old n8n, for an object that is gone. n8n answers 404 to both;
// for a missing object the message names it.
func explainFeatureOff(err error, feature string) error {
	var apiErr *APIError
	if !IsNotFound(err) || !errors.As(err, &apiErr) || !strings.EqualFold(apiErr.Message, "not found") {
		return err
	}
	return fmt.Errorf("%s\n\n%s are not available on this n8n instance. Check that its version supports them "+
		"and that n8n's AI features are not switched off", err.Error(), feature)
}
