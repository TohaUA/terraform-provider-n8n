package provider

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

func mustDefinition(t *testing.T, s string) map[string]any {
	t.Helper()
	d, err := normalizeDefinition(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestNormalizeDefinition_KeepsOnlyManagedKeys(t *testing.T) {
	export, err := os.ReadFile("testdata/ui_export.json")
	if err != nil {
		t.Fatal(err)
	}
	d := mustDefinition(t, string(export))
	var keys []string
	for k := range d {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"connections", "nodes", "settings"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
}

func TestNormalizeDefinition_DefaultsSettings(t *testing.T) {
	d := mustDefinition(t, `{"nodes":[],"connections":{}}`)
	if s, ok := d["settings"].(map[string]any); !ok || len(s) != 0 {
		t.Errorf("settings = %#v, want an empty object", d["settings"])
	}
}

func TestNormalizeDefinition_Rejects(t *testing.T) {
	for in, want := range map[string]string{
		`{"connections":{}}`:                          "nodes",
		`{"nodes":[]}`:                                "connections",
		`{"nodes":{},"connections":{}}`:               "nodes",
		`{"nodes":[],"connections":[]}`:               "connections",
		`{"nodes":[],"connections":{},"settings":[]}`: "settings",
		`{"nodes":["x"],"connections":{}}`:            "nodes",
		`[]`:                                          "object",
		`null`:                                        "object",
		`{`:                                           "JSON",
	} {
		if _, err := normalizeDefinition(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("normalizeDefinition(%s) error = %v, want mention of %q", in, err, want)
		}
	}
}

func TestSameDefinition(t *testing.T) {
	base := `{"nodes":[{"name":"A","parameters":{"x":1}}],"connections":{}}`
	for in, want := range map[string]bool{
		`{ "connections": {}, "nodes": [ {"parameters": {"x": 1}, "name": "A"} ] }`:             true,
		`{"nodes":[{"name":"A","parameters":{"x":1}}],"connections":{},"settings":{},"id":"z"}`: true,
		`{"nodes":[{"name":"A","parameters":{"x":2}}],"connections":{}}`:                        false,
		`{"nodes":[{"name":"A","parameters":{}}],"connections":{}}`:                             false,
		`{"nodes":[{"name":"A","parameters":{"x":1,"y":2}}],"connections":{}}`:                  false,
	} {
		if got := sameDefinition(base, in); got != want {
			t.Errorf("sameDefinition(%s) = %v, want %v", in, got, want)
		}
		if got := sameDefinition(in, base); got != want {
			t.Errorf("sameDefinition reversed (%s) = %v, want %v", in, got, want)
		}
	}
}

func TestCarryNodeIDs(t *testing.T) {
	remote := mustDefinition(t, `{"connections":{},"nodes":[
		{"name":"A","id":"ra","webhookId":"wa"},
		{"name":"B","id":"rb"},
		{"name":"Twin","id":"t1"},{"name":"Twin","id":"t2"}]}`)["nodes"].([]any)
	configured := mustDefinition(t, `{"connections":{},"nodes":[
		{"name":"A"},{"name":"B","id":"mine"},{"name":"Twin"},{"name":"New"},{}]}`)["nodes"].([]any)

	got, err := json.Marshal(carryNodeIDs(configured, remote))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"ra","name":"A","webhookId":"wa"},{"id":"mine","name":"B"},{"name":"Twin"},{"name":"New"},{}]`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if _, changed := configured[0].(map[string]any)["id"]; changed {
		t.Error("carryNodeIDs changed its input")
	}
}

func TestReconcileDefinition(t *testing.T) {
	prior := `{ "nodes": [{"name":"A","parameters":{"x":1}}], "connections": {}, "settings": {"timezone":"UTC","executionTimeout":-1} }`
	for name, tc := range map[string]struct {
		remote string
		keep   bool
	}{
		"defaults added":    {`{"nodes":[{"name":"A","id":"g","parameters":{"x":1}}],"connections":{},"settings":{"timezone":"UTC","executionTimeout":-1,"executionOrder":"v1"}}`, true},
		"setting dropped":   {`{"nodes":[{"name":"A","parameters":{"x":1}}],"connections":{},"settings":{"timezone":"UTC"}}`, true},
		"setting changed":   {`{"nodes":[{"name":"A","parameters":{"x":1}}],"connections":{},"settings":{"timezone":"Europe/Kyiv"}}`, false},
		"parameter changed": {`{"nodes":[{"name":"A","parameters":{"x":2}}],"connections":{},"settings":{"timezone":"UTC","executionTimeout":-1}}`, false},
		"node added":        {`{"nodes":[{"name":"A","parameters":{"x":1}},{"name":"B"}],"connections":{},"settings":{"timezone":"UTC","executionTimeout":-1}}`, false},
		"node removed":      {`{"nodes":[],"connections":{},"settings":{"timezone":"UTC","executionTimeout":-1}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := reconcileDefinition(prior, mustDefinition(t, tc.remote))
			if err != nil {
				t.Fatal(err)
			}
			if (got == prior) != tc.keep {
				t.Errorf("kept prior = %v, want %v; got %s", got == prior, tc.keep, got)
			}
			if !tc.keep && !sameDefinition(got, tc.remote) {
				t.Errorf("result does not describe the remote: %s", got)
			}
		})
	}
	got, err := reconcileDefinition("", mustDefinition(t, `{"nodes":[],"connections":{}}`))
	if err != nil || got != `{"connections":{},"nodes":[],"settings":{}}` {
		t.Errorf("without prior: %s, %v", got, err)
	}
}

// n8n stores numbers as float64, so its copy of a larger one is not drift. A
// change of that number in the configuration still is a change.
func TestLargeNumbers(t *testing.T) {
	definition := func(number string) string {
		return `{"nodes":[{"name":"A","parameters":{"x":` + number + `}}],"connections":{"A":{"main":[[{"node":"A","type":"main","index":` + number + `}]]}}}`
	}
	prior := definition("9007199254740993")
	if got, err := reconcileDefinition(prior, mustDefinition(t, definition("9007199254740992"))); err != nil || got != prior {
		t.Errorf("rounding is reported as drift: %s, %v", got, err)
	}
	if got, err := reconcileDefinition(prior, mustDefinition(t, definition("9007199254740994"))); err != nil || got == prior {
		t.Errorf("a real change is not reported (err = %v)", err)
	}
	if sameDefinition(prior, definition("9007199254740992")) {
		t.Error("a change of the configuration is not planned")
	}
}

func TestRemovedSettings(t *testing.T) {
	old := map[string]any{"b": 1, "a": 2, "c": 3}
	if got := removedSettings(old, map[string]any{"c": 9}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("got %v", got)
	}
}

func TestPublishedState(t *testing.T) {
	live := &client.Workflow{VersionID: "v1", ActiveVersionID: "v1"}
	draftOnLive := &client.Workflow{VersionID: "v2", ActiveVersionID: "v1"}
	off := &client.Workflow{VersionID: "v1"}
	for name, tc := range map[string]struct {
		prior types.Bool
		w     *client.Workflow
		want  bool
	}{
		"live":                                 {types.BoolValue(true), live, true},
		"off":                                  {types.BoolValue(true), off, false},
		"draft must be published":              {types.BoolValue(true), draftOnLive, false},
		"draft still needs unpublishing":       {types.BoolValue(false), draftOnLive, true},
		"published in the UI is noticed":       {types.BoolValue(false), live, true},
		"import of a live workflow with draft": {types.BoolNull(), draftOnLive, true},
	} {
		if got := publishedState(tc.prior, tc.w); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}
