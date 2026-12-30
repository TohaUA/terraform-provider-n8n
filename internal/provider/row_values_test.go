package provider

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

func TestEncodeValue(t *testing.T) {
	for _, tc := range []struct{ typ, in, want string }{
		{"number", "1.50", `1.5`},
		{"number", "-7", `-7`},
		{"number", "1e3", `1000`},
		{"boolean", "true", `true`},
		{"boolean", "false", `false`},
		{"date", "2026-01-02", `"2026-01-02T00:00:00.000Z"`},
		{"date", "2026-01-02T02:00:00+02:00", `"2026-01-02T00:00:00.000Z"`},
		{"date", "2026-01-02T03:04:05.678Z", `"2026-01-02T03:04:05.678Z"`},
		{"string", " 1.50 ", `" 1.50 "`},
		{"string", "", `""`},
	} {
		v, err := encodeValue(tc.typ, tc.in)
		if err != nil {
			t.Errorf("encodeValue(%s, %q): %v", tc.typ, tc.in, err)
			continue
		}
		if got, _ := json.Marshal(v); string(got) != tc.want {
			t.Errorf("encodeValue(%s, %q) = %s, want %s", tc.typ, tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct{ typ, in string }{
		{"number", ""}, {"number", "seven"}, {"number", " 7"}, {"number", "0x10"}, {"number", "NaN"}, {"number", "1e400"}, {"number", "007"},
		{"boolean", "TRUE"}, {"boolean", "yes"}, {"boolean", "1"}, {"boolean", ""},
		{"date", "2026-02-30"}, {"date", "02.01.2026"}, {"date", "2026-01-02 03:04"}, {"date", ""},
		// n8n stores this one as 2001.
		{"date", "0001-01-01"},
		{"date", "9999-12-31T23:00:00-05:00"},
		{"json", "{}"},
	} {
		if v, err := encodeValue(tc.typ, tc.in); err == nil {
			t.Errorf("encodeValue(%s, %q) = %v, want an error", tc.typ, tc.in, v)
		}
	}
}

func TestSameValue(t *testing.T) {
	for _, tc := range []struct {
		typ, configured string
		remote          any
		want            bool
	}{
		{"number", "1.50", json.Number("1.5"), true},
		{"number", "9007199254740993", json.Number("9007199254740992"), true},
		{"number", "1.5", json.Number("1.6"), false},
		{"number", "0", nil, false},
		{"number", "x", json.Number("0"), false},
		{"boolean", "true", true, true},
		{"boolean", "true", false, false},
		{"boolean", "false", nil, false},
		{"date", "2026-01-02", "2026-01-02T00:00:00.000Z", true},
		{"date", "2026-01-02T02:00:00+02:00", "2026-01-02T00:00:00.000Z", true},
		{"date", "2026-01-02T00:00:00.123456Z", "2026-01-02T00:00:00.123Z", true},
		{"date", "2026-01-02", "2026-01-03T00:00:00.000Z", false},
		{"string", "1.50", "1.5", false},
		{"string", "TRUE", "TRUE", true},
		{"string", "", "", true},
		{"string", "", nil, false},
	} {
		if got := sameValue(tc.typ, tc.configured, tc.remote); got != tc.want {
			t.Errorf("sameValue(%s, %q, %v) = %v, want %v", tc.typ, tc.configured, tc.remote, got, tc.want)
		}
	}
}

func TestReconcileValues(t *testing.T) {
	columns := []client.DataTableColumn{{Name: "n", Type: "number"}, {Name: "s", Type: "string"}, {Name: "b", Type: "boolean"}, {Name: "x", Type: "string"}}
	row := map[string]any{"id": json.Number("1"), "createdAt": "2026-01-02T00:00:00.000Z", "n": json.Number("1.5"), "s": "changed", "b": nil, "x": "unmanaged"}
	str, null := types.StringValue, types.StringNull()

	prior := map[string]types.String{"n": str("1.50"), "s": str("old"), "b": str("true"), "gone": str("y")}
	want := map[string]types.String{"n": str("1.50"), "s": str("changed"), "b": null}
	if got := reconcileValues(prior, columns, row); !maps.Equal(got, want) {
		t.Errorf("refresh = %v, want %v", got, want)
	}
	want = map[string]types.String{"n": str("1.5"), "s": str("changed"), "x": str("unmanaged")}
	if got := reconcileValues(nil, columns, row); !maps.Equal(got, want) {
		t.Errorf("import = %v, want %v", got, want)
	}
	row["b"] = false
	want = map[string]types.String{"b": str("false")}
	if got := reconcileValues(map[string]types.String{"b": null}, columns, row); !maps.Equal(got, want) {
		t.Errorf("a cleared column that has a value again = %v, want %v", got, want)
	}
}
