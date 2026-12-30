package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// Tests for situations in which a careless provider loses data or hides a problem.

func TestReconcileDefinition_LeavesOutUnmanagedSections(t *testing.T) {
	remote := `{"nodes":[{"name":"A","x":2}],"connections":{},"pinData":{"A":[{"json":{}}]},"nodeGroups":[{"id":"g"}]}`
	want := `{"connections":{},"nodes":[{"name":"A","x":2}],"settings":{}}`
	for _, prior := range []string{"", `{"nodes":[{"name":"A","x":1}],"connections":{}}`} {
		got, err := reconcileDefinition(prior, mustDefinition(t, remote))
		if err != nil || got != want {
			t.Errorf("prior %q: got %s, %v; want %s", prior, got, err, want)
		}
	}
	managed := `{"nodes":[{"name":"A","x":2}],"connections":{},"pinData":{"A":[{"json":{"old":1}}]}}`
	got, err := reconcileDefinition(managed, mustDefinition(t, remote))
	if err != nil || !strings.Contains(got, "pinData") || strings.Contains(got, "nodeGroups") {
		t.Errorf("managed pinData: got %s, %v", got, err)
	}
}

func TestReconcileDefinition_NoticesEditsThatOnlyAdd(t *testing.T) {
	prior := `{"nodes":[{"name":"A"},{"name":"B"}],"connections":{}}`
	for name, remote := range map[string]string{
		"connection added": `{"nodes":[{"name":"A"},{"name":"B"}],"connections":{"A":{"main":[[{"node":"B","type":"main","index":0}]]}}}`,
		"node disabled":    `{"nodes":[{"name":"A","disabled":true},{"name":"B"}],"connections":{}}`,
	} {
		if got, err := reconcileDefinition(prior, mustDefinition(t, remote)); err != nil || got == prior {
			t.Errorf("%s: not reported (err = %v)", name, err)
		}
	}
	enabled := `{"nodes":[{"name":"A","disabled":false},{"name":"B"}],"connections":{}}`
	if got, err := reconcileDefinition(prior, mustDefinition(t, enabled)); err != nil || got != prior {
		t.Errorf("disabled = false is the default, got %s, %v", got, err)
	}
}

// Pinned data comes from the editor. Terraform must not delete it just because
// the configuration does not mention it.
func TestAccWorkflow_keepsUnmanagedPinData(t *testing.T) {
	name, path := randName(), randName()
	pinned := withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
		if len(w.PinData) != 1 {
			return fmt.Errorf("pinData = %v, want it kept", w.PinData)
		}
		return nil
	})
	workflowTest(t,
		resource.TestStep{
			Config: workflowConfig(name, webhookDefinition(path, "GET", `{}`), ""),
			Check: withWorkflow(t, func(ctx context.Context, c *client.Client, w *client.Workflow) error {
				w.Nodes[0].(map[string]any)["parameters"].(map[string]any)["httpMethod"] = "DELETE"
				return c.UpdateWorkflow(ctx, w.ID, map[string]any{
					"name": w.Name, "nodes": w.Nodes, "connections": w.Connections, "settings": w.Settings,
					"pinData": map[string]any{"Hook": []any{map[string]any{"json": map[string]any{"a": 1}}}},
				}, false)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: workflowConfig(name, webhookDefinition(path, "GET", `{}`), ""), Check: pinned},
		resource.TestStep{Config: workflowConfig(name, webhookDefinition(path, "POST", `{}`), ""), Check: pinned},
	)
}

// A workflow whose triggers failed to start still has an active version. The
// next plan has to offer to publish it again.
func TestAccWorkflow_failedPublishIsRetried(t *testing.T) {
	var failing atomic.Bool
	var publishes atomic.Int32
	provider := interceptingProxy(t, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/publish") {
			publishes.Add(1)
			failing.Store(publishes.Load() == 1)
		}
		if failing.Load() && strings.HasSuffix(r.URL.Path, "/publication-status") {
			_, _ = io.WriteString(w, `{"status":"failed","errorMessage":"trigger exploded"}`)
			return true
		}
		return false
	})
	name, def := randName(), webhookDefinition(randName(), "GET", `{}`)
	off := provider + workflowConfig(name, def, "")
	live := provider + workflowConfig(name, def, "published = true")
	workflowTest(t,
		resource.TestStep{Config: off},
		resource.TestStep{Config: live, ExpectError: regexp.MustCompile(`trigger\s+exploded`)},
		resource.TestStep{
			Config:           live,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(wf, plancheck.ResourceActionUpdate)}},
		},
		resource.TestStep{
			PreConfig: func() {
				if n := publishes.Load(); n != 2 {
					t.Errorf("published %d times, want 2", n)
				}
			},
			Config: live, ConfigPlanChecks: emptyPlan(),
		},
	)
}

// The ID must survive, because workflows refer to credentials by ID. The data
// version stays the same here: a new type always needs its data.
func TestAccCredential_typeChangesInPlace(t *testing.T) {
	name := randName()
	header := fmt.Sprintf(`
resource "n8n_credential" "c" {
  name            = %q
  type            = "httpHeaderAuth"
  data_wo         = jsonencode({ name = "X-Test", value = "v" })
  data_wo_version = 1
}
`, name)
	credentialTest(t,
		resource.TestStep{Config: credentialConfig(name, "s", 1, "")},
		resource.TestStep{
			Config:           header,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(cred, plancheck.ResourceActionUpdate)}},
		},
		resource.TestStep{Config: header, ConfigPlanChecks: emptyPlan()},
	)
}

// Only owners and admins may list credentials, and only the list names the project.
func TestAccCredential_memberKey(t *testing.T) {
	provider := interceptingProxy(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/credentials" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
			return true
		}
		return false
	})
	name := randName()
	credentialTest(t,
		resource.TestStep{
			Config:            provider + credentialConfig(name, "s", 1, ""),
			ConfigStateChecks: []statecheck.StateCheck{statecheck.ExpectKnownValue(cred, tfjsonpath.New("project_id"), knownvalue.Null())},
		},
		resource.TestStep{Config: provider + credentialConfig(name, "s", 1, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: provider + credentialConfig(name+"b", "s", 1, "")},
	)
}

// After an import the first version number sends the data again, which wipes
// the tokens of an OAuth credential.
func TestResendsAfterImport(t *testing.T) {
	null, one, two := types.Int64Null(), types.Int64Value(1), types.Int64Value(2)
	for _, tc := range []struct {
		before, after types.Int64
		want          bool
	}{{null, one, true}, {one, two, false}, {one, one, false}, {null, null, false}} {
		if got := resendsAfterImport(tc.before, tc.after); got != tc.want {
			t.Errorf("resendsAfterImport(%s, %s) = %v", tc.before, tc.after, got)
		}
	}
}

func TestAccProjectAliasIsRejected(t *testing.T) {
	for typ, rest := range map[string]string{
		"n8n_folder":     ``,
		"n8n_data_table": `columns = []`,
		"n8n_credential": "type = \"httpBasicAuth\"\n data_wo = \"{}\"",
		"n8n_workflow":   "definition = jsonencode({ nodes = [], connections = {} })",
	} {
		t.Run(typ, func(t *testing.T) {
			resource.ParallelTest(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccFactories,
				Steps: []resource.TestStep{{
					Config:      fmt.Sprintf("resource %q \"x\" {\n name = \"tfacc-x\"\n project_id = \"personal\"\n %s\n}\n", typ, rest),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(`none\s+of`),
				}},
			})
		})
	}
}
