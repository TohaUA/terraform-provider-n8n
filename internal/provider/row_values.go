package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// n8nTimestamp is how n8n writes dates: UTC, cut off after the milliseconds.
const n8nTimestamp = "2006-01-02T15:04:05.000Z"

// n8n itself takes "", " 7 " and "0x10" for numbers and turns them into
// something else, so only plain decimals are allowed.
var decimalPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// encodeValue converts a configured value to what n8n expects for the column
// type. Its errors leave the value out, because it may be marked as sensitive.
func encodeValue(typ, s string) (any, error) {
	switch typ {
	case columnString:
		return s, nil
	case columnNumber:
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || !decimalPattern.MatchString(s) {
			return nil, errors.New("the value of a number column must be a decimal number, such as 1.5")
		}
		return f, nil
	case columnBoolean:
		if s != "true" && s != "false" {
			return nil, errors.New("the value of a boolean column must be true or false, in lower case")
		}
		return s == "true", nil
	case columnDate:
		d, err := time.Parse(time.RFC3339, s)
		if err != nil {
			d, err = time.Parse(time.DateOnly, s)
		}
		if err != nil {
			return nil, errors.New("the value of a date column must look like 2026-01-02 or 2026-01-02T15:04:05Z")
		}
		d = d.UTC()
		// n8n moves the years 0 to 99 to the 20th and 21st century.
		if d.Year() < 100 || d.Year() > 9999 {
			return nil, errors.New("the value of a date column must be between the years 100 and 9999")
		}
		return d.Format(n8nTimestamp), nil
	default:
		return nil, fmt.Errorf("this provider does not know the column type %q", typ)
	}
}

// sameValue reports whether remote is what n8n makes of the configured value.
func sameValue(typ, configured string, remote any) bool {
	want, err := encodeValue(typ, configured)
	if err != nil || remote == nil {
		return false
	}
	switch v := remote.(type) {
	case json.Number:
		got, err := v.Float64()
		return err == nil && want == got
	case string:
		got, err := encodeValue(typ, v)
		return err == nil && want == got
	default:
		return want == remote
	}
}

func formatValue(remote any) string { return fmt.Sprint(remote) }

// reconcileValues returns the values for the state. It keeps the configured
// spelling of unchanged values and ignores columns that prior does not name.
// Without prior, as after an import, it returns every value that is not null.
func reconcileValues(prior map[string]types.String, columns []client.DataTableColumn, row map[string]any) map[string]types.String {
	out := map[string]types.String{}
	for _, c := range columns {
		known, managed := prior[c.Name]
		remote := row[c.Name]
		switch {
		case prior != nil && !managed:
		case remote == nil:
			if managed {
				out[c.Name] = types.StringNull()
			}
		case managed && !known.IsNull() && sameValue(c.Type, known.ValueString(), remote):
			out[c.Name] = known
		default:
			out[c.Name] = types.StringValue(formatValue(remote))
		}
	}
	return out
}
