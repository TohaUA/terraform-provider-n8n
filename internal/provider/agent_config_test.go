package provider

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/tohaua/terraform-provider-n8n/internal/jsonsubset"
)

func mustObject(t *testing.T, s string) map[string]any {
	t.Helper()
	if s == "" {
		return nil
	}
	v, err := jsonsubset.Decode(s)
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReconcileConfig(t *testing.T) {
	const prior = `{ "name": "a", "model": "", "instructions": "hi", "nope": 1, "description": " d ", "config": {"maxIterations": 5} }`
	const defaults = `"tools":[],"skills":[],"integrations":[],"personalisation":{"icon":"bot"},`
	const rest = `"name":"a","model":"","description":"d","config":{"maxIterations":5}`
	saved := `{` + defaults + rest + `,"instructions":"hi"}`

	for name, tc := range map[string]struct{ remote, want string }{
		"nothing changed":         {saved, prior},
		"personalisation changed": {strings.Replace(saved, "bot", "cat", 1), prior},
		"defaults gone":           {`{` + rest + `,"instructions":"hi"}`, prior},
		"instructions changed":    {`{` + defaults + rest + `,"instructions":"new"}`, `{"config":{"maxIterations":5},"description":"d","instructions":"new","model":"","name":"a"}`},
		"tool added":              {strings.Replace(saved, `"tools":[]`, `"tools":[{"type":"custom","id":"t"}]`, 1), `{"config":{"maxIterations":5},"description":"d","instructions":"hi","model":"","name":"a","tools":[{"id":"t","type":"custom"}]}`},
		"skill added":             {strings.Replace(saved, `"skills":[]`, `"skills":[{"type":"skill","id":"s"}]`, 1), `{"config":{"maxIterations":5},"description":"d","instructions":"hi","model":"","name":"a","skills":[{"id":"s","type":"skill"}]}`},
		"channel added":           {strings.Replace(saved, `"integrations":[]`, `"integrations":[{"type":"n8n_chat"}]`, 1), `{"config":{"maxIterations":5},"description":"d","instructions":"hi","integrations":[{"type":"n8n_chat"}],"model":"","name":"a"}`},
		"nested setting added":    {strings.Replace(saved, `"maxIterations":5`, `"maxIterations":5,"reasoning":"low"`, 1), `{"config":{"maxIterations":5,"reasoning":"low"},"description":"d","instructions":"hi","model":"","name":"a"}`},
		"description removed":     {strings.Replace(saved, `"description":"d",`, ``, 1), `{"config":{"maxIterations":5},"instructions":"hi","model":"","name":"a"}`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := reconcileConfig(prior, mustObject(t, saved), mustObject(t, tc.remote))
			if err != nil || got != tc.want {
				t.Errorf("got  %s, %v\nwant %s", got, err, tc.want)
			}
		})
	}
}

// n8n adds these by itself, so they are not something that a person changed.
func TestReconcileConfig_LeavesOutWhatN8nDerived(t *testing.T) {
	prior := `{"name":"a","model":"openai/m","instructions":"hi","config":{"webSearch":{"enabled":true}}}`
	saved := `{"name":"a","model":"openai/m","instructions":"hi","config":{"webSearch":{"enabled":true}},"providerTools":{"openai.web_search":{"x":1}}}`
	got, err := reconcileConfig(prior, mustObject(t, saved), mustObject(t, strings.Replace(saved, "hi", "new", 1)))
	if want := `{"config":{"webSearch":{"enabled":true}},"instructions":"new","model":"openai/m","name":"a"}`; err != nil || got != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
	changed := strings.Replace(saved, `"x":1`, `"x":2`, 1)
	if got, err := reconcileConfig(prior, mustObject(t, saved), mustObject(t, changed)); err != nil || !strings.Contains(got, `"x":2`) {
		t.Errorf("a changed provider tool is not reported: %s, %v", got, err)
	}
}

func TestReconcileConfig_ManagedPersonalisation(t *testing.T) {
	prior := `{"name":"a","model":"","instructions":"hi","personalisation":{"icon":"bot"}}`
	saved := `{"name":"a","model":"","instructions":"hi","personalisation":{"icon":"bot","gradient":{"angle":1}}}`
	if got, err := reconcileConfig(prior, mustObject(t, saved), mustObject(t, saved)); err != nil || got != prior {
		t.Errorf("got %s, %v", got, err)
	}
	if got, err := reconcileConfig(prior, mustObject(t, saved), mustObject(t, strings.Replace(saved, "bot", "cat", 1))); err != nil || !strings.Contains(got, "cat") {
		t.Errorf("a changed icon is not reported: %s, %v", got, err)
	}
}

func TestReconcileConfig_Import(t *testing.T) {
	remote := `{"name":"a","model":"","instructions":"hi","tools":[{"id":"t","type":"custom"}],"skills":[],"personalisation":{"icon":"bot"}}`
	want := `{"instructions":"hi","model":"","name":"a","skills":[],"tools":[{"id":"t","type":"custom"}]}`
	if got, err := reconcileConfig("", nil, mustObject(t, remote)); err != nil || got != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
}

func TestSameConfig(t *testing.T) {
	base := `{"name":"a","model":"","instructions":"hi"}`
	for in, want := range map[string]bool{
		`{ "instructions": "hi", "model": "", "name": "a" }`:                         true,
		`{"name":"a","model":"","instructions":"hi","tools":[],"config":{}}`:         true,
		`{"name":"a","model":"","instructions":"ho"}`:                                false,
		`{"name":"a","model":"","instructions":"hi","nope":1}`:                       false,
		`{"name":"a","model":"","instructions":"hi","personalisation":{"icon":"x"}}`: false,
	} {
		if got := sameConfig(base, in); got != want {
			t.Errorf("sameConfig(%s) = %v, want %v", in, got, want)
		}
		if got := sameConfig(in, base); got != want {
			t.Errorf("sameConfig reversed (%s) = %v, want %v", in, got, want)
		}
	}
}

func TestDroppedKeys(t *testing.T) {
	configured := `{"nope":1,"a":{"b":2,"c":3},"list":[{"x":1,"y":2}],"gone":[1,2],"credential":"id","empty":[],"blank":"","pad":" p "}`
	remote := `{"a":{"c":3,"z":1},"list":[{"x":1}],"gone":[1],"credential":"","pad":"p"}`
	if got := droppedKeys(mustObject(t, configured), mustObject(t, remote)); !reflect.DeepEqual(got, []string{"a.b", "list[0].y", "nope"}) {
		t.Errorf("dropped = %q", got)
	}
	if got := lostReferences(mustObject(t, configured), mustObject(t, remote)); !reflect.DeepEqual(got, []string{"credential", "gone"}) {
		t.Errorf("lost = %q", got)
	}
}

func TestUpdateConfig(t *testing.T) {
	configured := `{"name":"a","model":"","instructions":"hi","skills":[{"type":"skill","id":"s"}]}`
	remote := `{"name":"old","model":"","instructions":"hi","description":"d","memory":{"enabled":true,"storage":"n8n"},
		"config":{"maxIterations":1},"tools":[{"type":"custom","id":"t"}],"integrations":[],"personalisation":{"icon":"bot"}}`
	want := `{"config":{},"description":"","instructions":"hi","memory":{"enabled":false,"storage":"n8n"},"model":"","name":"a",` +
		`"skills":[{"id":"s","type":"skill"}],"tools":[]}`
	in := mustObject(t, configured)
	if got := toJSON(t, updateConfig(in, mustObject(t, remote))); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if _, changed := in["tools"]; changed {
		t.Error("updateConfig changed its input")
	}
}

func TestDecodeConfig_Rejects(t *testing.T) {
	for in, want := range map[string]string{
		`{`:                               "JSON",
		`[]`:                              "object",
		`{"model":"","instructions":"x"}`: "name",
		`{"name":"","model":"","instructions":"x"}`:                                "name",
		`{"name":"` + strings.Repeat("x", 129) + `","model":"","instructions":""}`: "128",
		// n8n counts such a character twice.
		`{"name":"` + strings.Repeat("\U0001F680", 65) + `","model":"","instructions":""}`: "128",
		`{"name":"a","instructions":"x"}`:                                                  "model",
		`{"name":"a","model":""}`:                                                          "instructions",
		`{"name":"a","model":1,"instructions":"x"}`:                                        "model",
	} {
		if _, err := decodeConfig(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("decodeConfig(%.60s) error = %v, want mention of %q", in, err, want)
		}
	}
}

func TestDecodeTools_Rejects(t *testing.T) {
	for in, want := range map[string]string{
		`[]`:                                 "object",
		`{"t":"x"}`:                          `"t"`,
		`{"t":{"descriptor":{"name":"t"}}}`:  "code",
		`{"t":{"code":"x"}}`:                 "descriptor",
		`{"t":{"code":"x","descriptor":{}}}`: "name",
		`{"t":{"code":"x","descriptor":{"name":"t"},"extra":1}}`: "extra",
	} {
		if _, err := decodeTools(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("decodeTools(%s) error = %v, want mention of %q", in, err, want)
		}
	}
}
