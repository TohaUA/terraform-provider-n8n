package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const wf = "n8n_workflow.w"

func webhookDefinition(path, method, settings string) string {
	return fmt.Sprintf(`{"nodes":[{"name":"Hook","type":"n8n-nodes-base.webhook","typeVersion":2,"position":[0,0],"parameters":{"path":%q,"httpMethod":%q}}],"connections":{},"settings":%s}`, path, method, settings)
}

func workflowConfig(name, definition, extra string) string {
	return fmt.Sprintf("resource \"n8n_workflow\" \"w\" {\n  name = %q\n  definition = <<-EOT\n%s\nEOT\n%s\n}\n", name, definition, extra)
}

// withWorkflow runs f on the live object behind n8n_workflow.w.
func withWorkflow(t *testing.T, f func(context.Context, *client.Client, *client.Workflow) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := resourceID(s, wf)
		if err != nil {
			return err
		}
		c := testAccClient(t)
		w, err := c.GetWorkflow(context.Background(), id)
		if err != nil {
			return err
		}
		return f(context.Background(), c, w)
	}
}

func workflowTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, rs := range s.RootModule().Resources {
				if rs.Type != "n8n_workflow" {
					continue
				}
				if _, err := testAccClient(t).GetWorkflow(context.Background(), rs.Primary.ID); !client.IsNotFound(err) {
					return fmt.Errorf("workflow %s still exists (err = %w)", rs.Primary.ID, err)
				}
			}
			return nil
		},
		Steps: steps,
	})
}

func TestAccWorkflow_basic(t *testing.T) {
	name, path := randName(), randName()
	get, post := webhookDefinition(path, "GET", `{"timezone":"UTC"}`), webhookDefinition(path, "POST", `{"timezone":"UTC"}`)
	reformatted := strings.ReplaceAll(strings.ReplaceAll(post, ",", " ,\n  "), ":", " : ")
	sameID := statecheck.CompareValue(compare.ValuesSame())
	var nodeID, webhookID string

	workflowTest(t,
		resource.TestStep{
			Config: workflowConfig(name, get, `description = "first"`),
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(wf, tfjsonpath.New("id")),
				statecheck.ExpectKnownValue(wf, tfjsonpath.New("published"), knownvalue.Bool(false)),
				statecheck.ExpectKnownValue(wf, tfjsonpath.New("project_id"), knownvalue.NotNull()),
			},
			Check: withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
				node := w.Nodes[0].(map[string]any)
				nodeID, _ = node["id"].(string)
				webhookID, _ = node["webhookId"].(string)
				if nodeID == "" || webhookID == "" || w.Description != "first" {
					return fmt.Errorf("unexpected workflow: %+v", w)
				}
				return nil
			}),
		},
		resource.TestStep{Config: workflowConfig(name, get, `description = "first"`), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config:            workflowConfig(name+"b", post, ""),
			ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(wf, tfjsonpath.New("id"))},
			Check: withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
				node := w.Nodes[0].(map[string]any)
				if m := node["parameters"].(map[string]any)["httpMethod"]; m != "POST" || w.Name != name+"b" || w.Description != "" {
					return fmt.Errorf("not updated: %+v", w)
				}
				if node["id"] != nodeID || node["webhookId"] != webhookID {
					return fmt.Errorf("the update changed the generated IDs: %v, had %s and %s", node, nodeID, webhookID)
				}
				return nil
			}),
		},
		resource.TestStep{Config: workflowConfig(name+"b", reformatted, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: wf, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"definition"}},
	)
}

func TestAccWorkflow_published(t *testing.T) {
	name, path := randName(), randName()
	get, post := webhookDefinition(path, "GET", `{}`), webhookDefinition(path, "POST", `{}`)
	liveIs := func(want bool) resource.TestCheckFunc {
		return withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
			if want && (w.ActiveVersionID == "" || w.ActiveVersionID != w.VersionID) || !want && w.ActiveVersionID != "" {
				return fmt.Errorf("activeVersionId = %q, versionId = %q, want live = %v", w.ActiveVersionID, w.VersionID, want)
			}
			return nil
		})
	}
	workflowTest(t,
		resource.TestStep{Config: workflowConfig(name, get, "published = true"), Check: liveIs(true)},
		resource.TestStep{Config: workflowConfig(name, get, "published = true"), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: workflowConfig(name, post, "published = true"), Check: liveIs(true)},
		resource.TestStep{Config: workflowConfig(name, post, ""), Check: liveIs(false)},
		resource.TestStep{Config: workflowConfig(name, post, ""), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccWorkflow_publishWithoutTrigger(t *testing.T) {
	workflowTest(t, resource.TestStep{
		Config:      workflowConfig(randName(), `{"nodes":[],"connections":{}}`, "published = true"),
		ExpectError: regexp.MustCompile(`no\s+trigger\s+node`),
	})
}

func TestAccWorkflow_uiExport(t *testing.T) {
	b, err := os.ReadFile("testdata/ui_export.json")
	if err != nil {
		t.Fatal(err)
	}
	export := strings.ReplaceAll(string(b), "__PATH__", randName())
	name := randName()
	workflowTest(t,
		resource.TestStep{Config: workflowConfig(name, export, "")},
		resource.TestStep{Config: workflowConfig(name, export, ""), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccWorkflow_largeNumber(t *testing.T) {
	cfg := workflowConfig(randName(), `{"nodes":[{"name":"Set","type":"n8n-nodes-base.set","typeVersion":3,"position":[0,0],"parameters":{"n":9007199254740993}}],"connections":{}}`, "")
	workflowTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccWorkflow_tags(t *testing.T) {
	name, a, b := randName(), randName(), randName()
	def := webhookDefinition(randName(), "GET", `{}`)
	tags := fmt.Sprintf("resource \"n8n_tag\" \"a\" { name = %q }\nresource \"n8n_tag\" \"b\" { name = %q }\n", a, b)
	count := func(want int) resource.TestCheckFunc {
		return withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
			if len(w.Tags) != want {
				return fmt.Errorf("tags = %v, want %d", w.Tags, want)
			}
			return nil
		})
	}
	workflowTest(t,
		resource.TestStep{Config: tags + workflowConfig(name, def, "tag_ids = [n8n_tag.a.id, n8n_tag.b.id]"), Check: count(2)},
		resource.TestStep{Config: tags + workflowConfig(name, def, "tag_ids = [n8n_tag.b.id, n8n_tag.a.id]"), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: tags + workflowConfig(name, def, "tag_ids = [n8n_tag.b.id]"), Check: count(1)},
		resource.TestStep{Config: tags + workflowConfig(name, def, "tag_ids = []"), Check: count(0)},
	)
}

func TestAccWorkflow_driftInNode(t *testing.T) {
	name, path := randName(), randName()
	def := webhookDefinition(path, "GET", `{}`)
	workflowTest(t,
		resource.TestStep{
			Config: workflowConfig(name, def, ""),
			Check: withWorkflow(t, func(ctx context.Context, c *client.Client, w *client.Workflow) error {
				w.Nodes[0].(map[string]any)["parameters"].(map[string]any)["httpMethod"] = "DELETE"
				return c.UpdateWorkflow(ctx, w.ID, map[string]any{"name": w.Name, "nodes": w.Nodes, "connections": w.Connections, "settings": w.Settings}, false)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config: workflowConfig(name, def, ""),
			Check: withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
				if m := w.Nodes[0].(map[string]any)["parameters"].(map[string]any)["httpMethod"]; m != "GET" {
					return fmt.Errorf("httpMethod = %v, want GET", m)
				}
				return nil
			}),
		},
	)
}

// Someone edits a live workflow in the UI without publishing. The edit adds
// only a field Terraform does not manage, so just the draft itself is drift.
func TestAccWorkflow_draftOnLive(t *testing.T) {
	name := randName()
	cfg := workflowConfig(name, webhookDefinition(randName(), "GET", `{}`), "published = true")
	workflowTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withWorkflow(t, func(ctx context.Context, c *client.Client, w *client.Workflow) error {
				w.Nodes[0].(map[string]any)["notes"] = "edited"
				return c.UpdateWorkflow(ctx, w.ID, map[string]any{"name": w.Name, "nodes": w.Nodes, "connections": w.Connections, "settings": w.Settings}, false)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccWorkflow_archived(t *testing.T) {
	cfg := workflowConfig(randName(), webhookDefinition(randName(), "GET", `{}`), "published = true")
	workflowTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withWorkflow(t, func(ctx context.Context, c *client.Client, w *client.Workflow) error {
				return c.ArchiveWorkflow(ctx, w.ID)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config:           cfg,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(wf, plancheck.ResourceActionUpdate)}},
			Check: withWorkflow(t, func(_ context.Context, _ *client.Client, w *client.Workflow) error {
				if w.IsArchived || w.ActiveVersionID == "" {
					return fmt.Errorf("archived = %v, activeVersionId = %q", w.IsArchived, w.ActiveVersionID)
				}
				return nil
			}),
		},
	)
}

func TestAccWorkflow_disappears(t *testing.T) {
	cfg := workflowConfig(randName(), webhookDefinition(randName(), "GET", `{}`), "")
	workflowTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withWorkflow(t, func(ctx context.Context, c *client.Client, w *client.Workflow) error {
				return c.DeleteWorkflow(ctx, w.ID)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
	)
}

func TestAccWorkflow_invalidDefinition(t *testing.T) {
	workflowTest(t, resource.TestStep{
		Config:      workflowConfig(randName(), `{"nodes":[]}`, ""),
		PlanOnly:    true,
		ExpectError: regexp.MustCompile(`connections`),
	})
}

func TestAccWorkflow_blankDescription(t *testing.T) {
	var steps []resource.TestStep
	for _, blank := range []string{`""`, `"  "`, `"\t\n"`, `"\u00a0"`} {
		steps = append(steps, resource.TestStep{
			Config:      workflowConfig(randName(), `{"nodes":[],"connections":{}}`, "description = "+blank),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`must\s+not\s+be\s+blank`),
		})
	}
	workflowTest(t, steps...)
}
