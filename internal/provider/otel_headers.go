package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type header struct{ name, value string }

func (h header) String() string { return h.name + "=" + h.value }

// n8n shows header names in the clear. Without this check the usual mistake
// "authorization: Bearer abc=" would make the token part of a name.
var headerNamePattern = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// maskedPrefix starts the text that n8n shows instead of a value.
const maskedPrefix = "__n8n_BLANK_VALUE_"

// parseHeaders reads the text as n8n does, but refuses what n8n would drop
// silently. Its errors give positions only, because the text holds secrets.
func parseHeaders(text string) ([]header, error) {
	var headers []header
	for i, pair := range strings.Split(text, ",") {
		pair = surroundingSpace.ReplaceAllString(pair, "")
		if pair == "" {
			continue
		}
		name, value, found := strings.Cut(pair, "=")
		h := header{surroundingSpace.ReplaceAllString(name, ""), surroundingSpace.ReplaceAllString(value, "")}
		problem := ""
		switch {
		case !found:
			problem = `has no "=". A value cannot contain a comma`
		case !headerNamePattern.MatchString(h.name):
			problem = `has no valid name before the "="`
		case strings.ContainsAny(h.value, "\r\n"):
			problem = "contains a line break. Separate headers with commas"
		case strings.HasPrefix(h.value, maskedPrefix):
			problem = "has the placeholder that n8n shows instead of the real value"
		case slices.ContainsFunc(headers, func(o header) bool { return o.name == h.name }):
			problem = "repeats the name of an earlier one"
		}
		if problem != "" {
			return nil, fmt.Errorf("header %d %s. Write name=value pairs with commas between them, such as x-tenant=acme,x-env=prod", i+1, problem)
		}
		headers = append(headers, h)
	}
	return headers, nil
}

// maskedHeaders reads the masked text that n8n returns.
func maskedHeaders(text string) []header {
	var headers []header
	for _, pair := range strings.Split(text, ",") {
		if name, value, found := strings.Cut(pair, "="); found {
			headers = append(headers, header{name, value})
		}
	}
	return headers
}

func namesOf(headers []header) []string {
	names := make([]string, len(headers))
	for i, h := range headers {
		names[i] = h.name
	}
	return names
}

// mergeHeaders builds the text for an update. A header that n8n has already
// goes back masked, which keeps its stored value, unless sendAll is set. Of the
// headers that are not configured only the dropped ones go: another one appeared
// after the plan, which did not say that it would be removed.
func mergeHeaders(configured []header, current string, dropped []string, sendAll bool) string {
	remote := maskedHeaders(current)
	var out []string
	for _, h := range configured {
		i := slices.IndexFunc(remote, func(o header) bool { return o.name == h.name })
		if !sendAll && i >= 0 && remote[i].value != "" {
			h = remote[i]
		}
		out = append(out, h.String())
	}
	for _, h := range remote {
		if !slices.Contains(dropped, h.name) && !slices.Contains(namesOf(configured), h.name) {
			out = append(out, h.String())
		}
	}
	return strings.Join(out, ",")
}

type headersValidator struct{}

func (headersValidator) Description(context.Context) string {
	return "must be name=value pairs with commas between them"
}

func (v headersValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (headersValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !isConfigured(req.ConfigValue) {
		return
	}
	if _, err := parseHeaders(req.ConfigValue.ValueString()); err != nil {
		// Without the path, because Terraform would print the line with the headers.
		resp.Diagnostics.AddError("Invalid "+req.Path.String(), err.Error())
	}
}
