package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const agent = "n8n_agent.a"

// agentConfig takes the inside of a jsonencode({ ... }) call.
func agentConfig(name, config, extra string) string {
	return fmt.Sprintf(`
resource "n8n_agent" "a" {
  config = jsonencode({
    name = %q
    %s
  })
  %s
}
`, name, config, extra)
}

const draftAgent = "model = \"\"\ninstructions = \"hi\"\n"

// liveAgent can be published. n8n does not call the model provider for that.
const liveAgent = "model = \"openai/gpt-4o\"\ncredential = n8n_credential.model.id\n"

func modelCredential(name string) string {
	return fmt.Sprintf(`
resource "n8n_credential" "model" {
  name            = %q
  type            = "openAiApi"
  data_wo         = jsonencode({ apiKey = "tfacc-not-a-key" })
  data_wo_version = 1
}
`, name)
}

// withAgent runs f on the live object behind n8n_agent.a.
func withAgent(t *testing.T, f func(context.Context, *client.Client, *client.Agent) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := resourceID(s, agent)
		if err != nil {
			return err
		}
		c := testAccClient(t)
		a, err := c.GetAgent(context.Background(), id)
		if err != nil {
			return err
		}
		return f(context.Background(), c, a)
	}
}

func rememberAgent(t *testing.T, id *string) resource.TestCheckFunc {
	return withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
		*id = a.ID
		return nil
	})
}

// editAgent changes the agent as a person would in the editor.
func editAgent(t *testing.T, change map[string]any) resource.TestCheckFunc {
	return withAgent(t, func(ctx context.Context, c *client.Client, a *client.Agent) error {
		return changeAgent(ctx, c, a, change)
	})
}

func changeAgent(ctx context.Context, c *client.Client, a *client.Agent, change map[string]any) error {
	config := map[string]any{"name": a.Config["name"], "model": a.Config["model"], "instructions": a.Config["instructions"]}
	for k, v := range change {
		config[k] = v
	}
	_, err := c.UpdateAgent(ctx, a.ID, config, a.ConfigHash)
	return err
}

func agentHas(t *testing.T, want map[string]string) resource.TestCheckFunc {
	return withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
		for k, v := range want {
			b, err := json.Marshal(a.Config[k])
			if err != nil {
				return err
			}
			if string(b) != v {
				return fmt.Errorf("config.%s = %s, want %s", k, b, v)
			}
		}
		return nil
	})
}

func agentTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: checkDestroyed("n8n_agent", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetAgent(ctx, rs.ID)
			return err
		}),
		Steps: steps,
	})
}

func TestAccAgent_basic(t *testing.T) {
	name := randName()
	// n8n trims the description, and a heredoc always ends in a newline.
	first := agentConfig(name, draftAgent+"description = \" padded \"\nconfig = { maxIterations = 5 }", "")
	second := agentConfig(name+"b", "model = \"\"\ninstructions = \"hello\\n\"\n", "")
	sameID := statecheck.CompareValue(compare.ValuesSame())
	var icon string
	agentTest(t,
		resource.TestStep{
			Config: first,
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(agent, tfjsonpath.New("id")),
				statecheck.ExpectKnownValue(agent, tfjsonpath.New("name"), knownvalue.StringExact(name)),
				statecheck.ExpectKnownValue(agent, tfjsonpath.New("published"), knownvalue.Bool(false)),
				statecheck.ExpectKnownValue(agent, tfjsonpath.New("available_in_mcp"), knownvalue.Bool(false)),
				statecheck.ExpectKnownValue(agent, tfjsonpath.New("project_id"), knownvalue.NotNull()),
			},
			Check: resource.ComposeTestCheckFunc(
				agentHas(t, map[string]string{"instructions": `"hi"`, "config": `{"maxIterations":5}`}),
				withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
					b, err := json.Marshal(a.Config["personalisation"])
					icon = string(b)
					return err
				}),
			),
		},
		resource.TestStep{Config: first, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: second,
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(agent, tfjsonpath.New("id")),
				statecheck.ExpectKnownValue(agent, tfjsonpath.New("name"), knownvalue.StringExact(name+"b")),
			},
			Check: resource.ComposeTestCheckFunc(
				agentHas(t, map[string]string{"instructions": `"hello\n"`, "config": `{}`, "description": `null`}),
				withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
					b, err := json.Marshal(a.Config["personalisation"])
					if err == nil && (string(b) != icon || icon == "null") {
						err = fmt.Errorf("personalisation changed from %s to %s", icon, b)
					}
					return err
				}),
			),
		},
		resource.TestStep{Config: second, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: agent, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"config"}},
	)
}

func TestAccAgent_published(t *testing.T) {
	name := randName()
	config := func(instructions, extra string) string {
		return modelCredential(name) + agentConfig(name, liveAgent+fmt.Sprintf("instructions = %q", instructions), extra)
	}
	liveIs := func(want bool) resource.TestCheckFunc {
		return withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
			if want && (a.ActiveVersionID == "" || a.ActiveVersionID != a.VersionID) || !want && a.ActiveVersionID != "" {
				return fmt.Errorf("activeVersionId = %q, versionId = %q, want live = %v", a.ActiveVersionID, a.VersionID, want)
			}
			return nil
		})
	}
	agentTest(t,
		resource.TestStep{Config: config("one", "published = true"), Check: liveIs(true)},
		resource.TestStep{Config: config("one", "published = true"), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: config("two", "published = true"), Check: liveIs(true)},
		resource.TestStep{Config: config("two", "published = true"), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: config("two", ""), Check: liveIs(false)},
		resource.TestStep{Config: config("two", ""), ConfigPlanChecks: emptyPlan()},
		// The last step leaves a live agent, so that destroy has to delete one.
		resource.TestStep{Config: config("two", "published = true"), Check: liveIs(true)},
	)
}

func TestAccAgent_publishUnconfigured(t *testing.T) {
	name := randName()
	failure := regexp.MustCompile(`(?s)configuration\s+has\s+errors`)
	agentTest(t,
		resource.TestStep{Config: agentConfig(name, draftAgent, "published = true"), ExpectError: failure},
		resource.TestStep{Config: agentConfig(name, draftAgent, "")},
		resource.TestStep{Config: agentConfig(name, draftAgent, "published = true"), ExpectError: failure},
		resource.TestStep{Config: agentConfig(name, draftAgent, ""), ConfigPlanChecks: emptyPlan()},
	)
}

// Somebody changes only the icon of a live agent, which Terraform does not
// manage. The unpublished draft itself still is drift.
func TestAccAgent_draftOnLive(t *testing.T) {
	name := randName()
	cfg := modelCredential(name) + agentConfig(name, liveAgent+"instructions = \"hi\"", "published = true")
	agentTest(t,
		resource.TestStep{
			Config:             cfg,
			Check:              editAgent(t, map[string]any{"personalisation": map[string]any{"icon": "cat"}}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config: cfg,
			Check: withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
				p, _ := a.Config["personalisation"].(map[string]any)
				if a.ActiveVersionID != a.VersionID || p["icon"] != "cat" {
					return fmt.Errorf("activeVersionId = %q, versionId = %q, icon = %v", a.ActiveVersionID, a.VersionID, p["icon"])
				}
				return nil
			}),
		},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAgent_archived(t *testing.T) {
	name := randName()
	cfg := modelCredential(name) + agentConfig(name, liveAgent+"instructions = \"hi\"", "published = true")
	agentTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withAgent(t, func(ctx context.Context, c *client.Client, a *client.Agent) error {
				return c.ArchiveAgent(ctx, a.ID)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config:           cfg,
			ConfigPlanChecks: expectUpdate(agent),
			Check: withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
				if a.IsArchived || a.ActiveVersionID == "" {
					return fmt.Errorf("archived = %v, activeVersionId = %q", a.IsArchived, a.ActiveVersionID)
				}
				return nil
			}),
		},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAgent_toolAddedInUI(t *testing.T) {
	name := randName()
	cfg := agentConfig(name, draftAgent, "")
	tools := []any{map[string]any{"type": "workflow", "workflow": "tfacc-none"}}
	adopted := agentConfig(name, draftAgent+`tools = [{ type = "workflow", workflow = "tfacc-none" }]`, "")
	agentTest(t,
		resource.TestStep{Config: cfg, Check: editAgent(t, map[string]any{"tools": tools}), ExpectNonEmptyPlan: true},
		// Copied into the configuration, it stays.
		resource.TestStep{Config: adopted, ConfigPlanChecks: emptyPlan(), Check: agentHas(t, map[string]string{"tools": `[{"type":"workflow","workflow":"tfacc-none"}]`})},
		resource.TestStep{Config: cfg, Check: agentHas(t, map[string]string{"tools": `[]`})},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
		// A setting inside a managed section, which an update would remove too.
		resource.TestStep{
			Config: agentConfig(name, draftAgent+"config = { maxIterations = 5 }", ""),
			Check: editAgent(t, map[string]any{
				"config": map[string]any{"maxIterations": 5, "toolCallConcurrency": 3}, "memory": map[string]any{"enabled": true, "storage": "n8n"},
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config:           agentConfig(name, draftAgent+"config = { maxIterations = 5 }", ""),
			ConfigPlanChecks: expectUpdate(agent),
			Check:            agentHas(t, map[string]string{"config": `{"maxIterations":5}`, "memory": `{"enabled":false,"storage":"n8n"}`}),
		},
		resource.TestStep{Config: agentConfig(name, draftAgent+"config = { maxIterations = 5 }", ""), ConfigPlanChecks: emptyPlan()},
	)
}

// Someone adds a tool after the plan was made, so the plan did not show that
// the update would remove it.
func TestAccAgent_changedAfterPlan(t *testing.T) {
	name := randName()
	var id string
	edit := planCheckFunc(func(ctx context.Context) error {
		c := testAccClient(t)
		a, err := c.GetAgent(ctx, id)
		if err != nil {
			return err
		}
		return changeAgent(ctx, c, a, map[string]any{"mcpServers": []any{map[string]any{"name": "m", "url": "https://example.com"}}})
	})
	agentTest(t,
		resource.TestStep{Config: agentConfig(name, draftAgent, ""), Check: rememberAgent(t, &id)},
		resource.TestStep{
			Config:           agentConfig(name, "model = \"\"\ninstructions = \"new\"", ""),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{edit}},
			ExpectError:      regexp.MustCompile(`nothing\s+was\s+overwritten`),
		},
		resource.TestStep{
			PreConfig: func() {
				a, err := testAccClient(t).GetAgent(context.Background(), id)
				if err != nil || a.Config["instructions"] != "hi" || len(a.Config["mcpServers"].([]any)) != 1 {
					t.Errorf("the agent was overwritten: %+v, %v", a, err)
				}
			},
			Config: agentConfig(name, draftAgent, ""),
		},
	)
}

func TestAccAgent_conflict(t *testing.T) {
	name := randName()
	var id string
	var edited atomic.Bool
	provider := interceptingProxy(t, func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && edited.CompareAndSwap(false, true) {
			a, err := testAccClient(t).GetAgent(context.Background(), id)
			if err == nil {
				err = changeAgent(context.Background(), testAccClient(t), a, map[string]any{"instructions": "theirs"})
			}
			if err != nil {
				t.Error(err)
			}
		}
		return false
	})
	agentTest(t,
		resource.TestStep{Config: provider + agentConfig(name, draftAgent, ""), Check: rememberAgent(t, &id)},
		resource.TestStep{
			Config:      provider + agentConfig(name, "model = \"\"\ninstructions = \"mine\"", ""),
			ExpectError: regexp.MustCompile(`nothing\s+was\s+overwritten`),
		},
		resource.TestStep{
			PreConfig: func() {
				if a, err := testAccClient(t).GetAgent(context.Background(), id); err != nil || a.Config["instructions"] != "theirs" {
					t.Errorf("the agent was overwritten: %+v, %v", a, err)
				}
			},
			Config: provider + agentConfig(name, "model = \"\"\ninstructions = \"mine\"", ""),
			Check:  agentHas(t, map[string]string{"instructions": `"mine"`}),
		},
	)
}

func testSkill(t *testing.T, name string) string {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test")
	}
	c := testAccClient(t)
	skill, err := c.CreateSkill(context.Background(), client.Skill{Name: name, Description: "d", Instructions: "i", Scope: scopeInstance})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// n8n refuses this while an agent still uses the skill.
		if err := c.DeleteSkill(context.Background(), skill.ID); err != nil {
			t.Error(err)
		}
	})
	return skill.ID
}

func TestAccAgent_withSkill(t *testing.T) {
	name := randName()
	a, b := testSkill(t, name+"a"), testSkill(t, name+"b")
	skills := func(ids ...string) string {
		out := ""
		for _, id := range ids {
			out += fmt.Sprintf("{ type = \"skill\", id = %q },", id)
		}
		return agentConfig(name, draftAgent+"skills = ["+out+"]", "")
	}
	// In both orders, because n8n might sort them.
	agentTest(t,
		resource.TestStep{Config: skills(a, b)},
		resource.TestStep{Config: skills(a, b), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: skills(b, a)},
		resource.TestStep{Config: skills(b, a), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: agentConfig(name, draftAgent, ""), Check: agentHas(t, map[string]string{"skills": `[]`})},
		resource.TestStep{Config: skills(a), Check: agentHas(t, map[string]string{"skills": fmt.Sprintf(`[{"id":%q,"type":"skill"}]`, a)})},
	)
}

// everythingGone is for configurations with resources of several types.
func everythingGone(t *testing.T) resource.TestCheckFunc {
	return resource.ComposeTestCheckFunc(
		checkDestroyed("n8n_agent", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetAgent(ctx, rs.ID)
			return err
		}),
		checkDestroyed("n8n_skill", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetSkill(ctx, rs.ID)
			return err
		}),
		checkDestroyed("n8n_credential", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetCredential(ctx, rs.ID)
			return err
		}),
	)
}

// n8n refuses to delete a skill in use, so the order of a destroy matters.
func TestAccAgent_withSkillAndCredential(t *testing.T) {
	name := randName()
	config := func(instructions string) string {
		return modelCredential(name) + skillConfig(name, fmt.Sprintf("%q", instructions), instanceWide) +
			agentConfig(name, liveAgent+"instructions = \"hi\"\nskills = [{ type = \"skill\", id = n8n_skill.s.id }]", "published = true")
	}
	uses := func(s *terraform.State) error {
		skill, errSkill := resourceID(s, skl)
		credential, errCredential := resourceID(s, "n8n_credential.model")
		if err := errors.Join(errSkill, errCredential); err != nil {
			return err
		}
		return resource.ComposeTestCheckFunc(
			agentHas(t, map[string]string{
				"credential": fmt.Sprintf("%q", credential),
				"skills":     fmt.Sprintf(`[{"id":%q,"type":"skill"}]`, skill),
			}),
			withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
				if a.ActiveVersionID == "" || a.ActiveVersionID != a.VersionID {
					return fmt.Errorf("the agent is not live: activeVersionId = %q, versionId = %q", a.ActiveVersionID, a.VersionID)
				}
				return nil
			}),
		)(s)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy:             everythingGone(t),
		Steps: []resource.TestStep{
			{Config: config("one"), Check: uses},
			{Config: config("one"), ConfigPlanChecks: emptyPlan()},
			// The agent refers to the skill only by ID, so it does not change.
			{Config: config("two"), Check: uses},
			{Config: config("two"), ConfigPlanChecks: emptyPlan()},
		},
	})
}

// Terraform deletes the skill before it updates the agent, unless told otherwise.
func TestAccAgent_skillRemovedTogether(t *testing.T) {
	name := randName()
	with := func(lifecycle string) string {
		return skillConfig(name, `"x"`, instanceWide+"\n"+lifecycle) +
			agentConfig(name, draftAgent+"skills = [{ type = \"skill\", id = n8n_skill.s.id }]", "")
	}
	without := agentConfig(name, draftAgent, "")
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy:             everythingGone(t),
		Steps: []resource.TestStep{
			{Config: with("")},
			{Config: without, ExpectError: regexp.MustCompile(`(?s)used\s+by.*create_before_destroy`)},
			{Config: with("lifecycle { create_before_destroy = true }")},
			{Config: without, Check: agentHas(t, map[string]string{"skills": `[]`})},
			{Config: without, ConfigPlanChecks: emptyPlan()},
		},
	})
}

// n8n saves the agent without the reference and reports success.
func TestAccAgent_missingReference(t *testing.T) {
	name := randName()
	good := agentConfig(name, draftAgent, "")
	agentTest(t,
		resource.TestStep{Config: good},
		resource.TestStep{
			Config:      agentConfig(name, draftAgent+`skills = [{ type = "skill", id = "skill_none" }]`, ""),
			ExpectError: regexp.MustCompile(`(?s)without\s+the\s+value\s+of:\s+"skills"`),
		},
		resource.TestStep{
			Config:      agentConfig(name, "model = \"openai/gpt-4o\"\ninstructions = \"hi\"\ncredential = \"none\"", ""),
			ExpectError: regexp.MustCompile(`(?s)without\s+the\s+value\s+of:\s+"credential"`),
		},
		resource.TestStep{Config: good, Check: agentHas(t, map[string]string{"model": `""`})},
		resource.TestStep{Config: good, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAgent_unknownKey(t *testing.T) {
	name := randName()
	cfg := agentConfig(name, draftAgent+"nope = 1\nconfig = { maxIterations = 5, zip = 2 }", "")
	agentTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: strings.Replace(cfg, "nope = 1", "nope = 2", 1)},
		resource.TestStep{Config: strings.Replace(cfg, "nope = 1", "nope = 2", 1), ConfigPlanChecks: emptyPlan()},
	)
}

func customTools(tools ...string) string {
	out := ""
	for _, tool := range tools {
		id, code, _ := strings.Cut(tool, ":")
		out += fmt.Sprintf("%s = { code = %q, descriptor = { name = %q, description = \"d\" } }\n", id, code, id)
	}
	return "tools = jsonencode({\n" + out + "})\n"
}

func toolReferences(ids ...string) string {
	out := ""
	for _, id := range ids {
		out += fmt.Sprintf("{ type = \"custom\", id = %q },", id)
	}
	return draftAgent + "tools = [" + out + "]\n"
}

func TestAccAgent_customTools(t *testing.T) {
	name := randName()
	both := agentConfig(name, toolReferences("one", "two"), customTools("one:return 1", "two:return 2")+"available_in_mcp = true")
	one := agentConfig(name, toolReferences("one"), customTools("one:return 1")+"available_in_mcp = true")
	codeOf := func(want string) resource.TestCheckFunc {
		return withAgent(t, func(_ context.Context, _ *client.Client, a *client.Agent) error {
			got := ""
			for _, id := range []string{"one", "two"} {
				tool, _ := a.Tools[id].(map[string]any)
				code, _ := tool["code"].(string)
				got += code + ";"
			}
			if got != want || !a.AvailableInMCP {
				return fmt.Errorf("tools = %q, want %q; available in MCP: %v", got, want, a.AvailableInMCP)
			}
			return nil
		})
	}
	agentTest(t,
		resource.TestStep{Config: both, Check: codeOf("return 1;return 2;")},
		resource.TestStep{Config: both, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: agent, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"config", "tools"}},
		resource.TestStep{Config: one, Check: codeOf("return 1;;")},
		resource.TestStep{Config: one, ConfigPlanChecks: emptyPlan()},
		// Not managed any more, the tool stays.
		resource.TestStep{Config: agentConfig(name, toolReferences("one"), ""), Check: codeOf("return 1;;")},
		resource.TestStep{Config: agentConfig(name, toolReferences("one"), ""), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAgent_createOnlyChanges(t *testing.T) {
	name := randName()
	config := func(code, extra string) string {
		return agentConfig(name, toolReferences("one"), customTools("one:"+code)+extra)
	}
	step := func(cfg, want string) resource.TestStep {
		return resource.TestStep{Config: cfg, PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	agentTest(t,
		resource.TestStep{Config: config("return 1", "")},
		step(config("return 2", ""), `(?s)cannot\s+be\s+added\s+or\s+changed.*"one"`),
		step(agentConfig(name, toolReferences("one", "two"), customTools("one:return 1", "two:x")), `(?s)cannot\s+be\s+added\s+or\s+changed.*"two"`),
		step(config("return 1", "available_in_mcp = true"), `MCP\s+access\s+cannot\s+be\s+changed`),
		step(config("return 1", `project_id = "elsewhere"`), `project\s+cannot\s+be\s+changed`),
		resource.TestStep{Config: config("return 1", "available_in_mcp = false"), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAgent_invalid(t *testing.T) {
	name := randName()
	step := func(cfg, want string) resource.TestStep {
		return resource.TestStep{Config: cfg, PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	agentTest(t,
		step(agentConfig("", draftAgent, ""), `"name"\s+is\s+required`),
		step(agentConfig(name, `instructions = "hi"`, ""), `"model"\s+is\s+required`),
		step(agentConfig(name, draftAgent, customTools("one:x")), `(?s)without\s+a\s+reference.*"one"`),
		step(agentConfig(name, toolReferences("one", "two"), customTools("one:x")), `(?s)without\s+source\s+text.*"two"`),
		step(agentConfig(name, draftAgent, `project_id = "personal"`), `project_id`),
	)
}

// An import cannot know the configuration, so what only n8n has must be in the plan.
func TestAccAgent_importKeepsAgent(t *testing.T) {
	name := randName()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test")
	}
	c := testAccClient(t)
	config := map[string]any{
		"name": name, "model": "", "instructions": "hi",
		"tools":           []any{map[string]any{"type": "workflow", "workflow": "tfacc-none"}},
		"personalisation": map[string]any{"icon": "cat"},
	}
	a, err := c.CreateAgent(context.Background(), client.AgentCreate{Name: name, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.DeleteAgent(context.Background(), a.ID); err != nil && !client.IsNotFound(err) {
			t.Error(err)
		}
	})
	cfg := fmt.Sprintf("import {\n  to = n8n_agent.a\n  id = %q\n}\n", a.ID) +
		agentConfig(name, draftAgent+`tools = [{ type = "workflow", workflow = "tfacc-none" }]`, "")
	agentTest(t,
		resource.TestStep{
			Config: cfg,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(agent, plancheck.ResourceActionNoop),
			}},
			Check: withAgent(t, func(_ context.Context, _ *client.Client, got *client.Agent) error {
				if p, _ := got.Config["personalisation"].(map[string]any); p["icon"] != "cat" || got.VersionID != a.VersionID {
					return fmt.Errorf("the import changed the agent: %+v", got)
				}
				return nil
			}),
		},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAgent_disappears(t *testing.T) {
	cfg := agentConfig(randName(), draftAgent, "")
	agentTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withAgent(t, func(ctx context.Context, c *client.Client, a *client.Agent) error {
				return c.DeleteAgent(ctx, a.ID)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
	)
}

// The test framework cannot see warnings, so these call the resource directly.

// newPrivate fills a field whose type cannot be named outside the framework.
func newPrivate(field any) {
	v := reflect.ValueOf(field).Elem()
	v.Set(reflect.New(v.Type().Elem()))
}

func warnings(diags diag.Diagnostics) string {
	var out []string
	for _, d := range diags.Warnings() {
		out = append(out, d.Summary()+": "+d.Detail())
	}
	return strings.Join(out, "\n")
}

func TestAgent_unknownKeyWarns(t *testing.T) {
	ctx := context.Background()
	c, calls := fakeServer(t, map[string]string{
		"POST /agents": `{"id":"A","name":"a","projectId":"P","configHash":"h","config":{"name":"a","model":"","instructions":"hi","config":{}}}`,
	})
	r := &agentResource{client: c}
	plan := tfsdk.Plan(configOnly(t, r, agentModel{
		Config:         types.StringValue(`{"name":"a","model":"","instructions":"hi","nope":1,"config":{"zip":2}}`),
		AvailableInMCP: types.BoolUnknown(), ProjectID: types.StringUnknown(),
	}))
	resp := fwresource.CreateResponse{State: tfsdk.State{Schema: plan.Schema, Raw: tftypes.NewValue(plan.Schema.Type().TerraformType(ctx), nil)}}
	newPrivate(&resp.Private)
	r.Create(ctx, fwresource.CreateRequest{Plan: plan}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := warnings(resp.Diagnostics); !strings.Contains(got, `"config.zip", "nope"`) {
		t.Errorf("warnings = %q, want both keys named", got)
	}
	if got := calls(); strings.Contains(got, "availableInMCP") || strings.Contains(got, "projectId") {
		t.Errorf("unset values were sent: %s", got)
	}
}

func TestAgent_warnsAboutRemovingWhatOthersAdded(t *testing.T) {
	ctx := context.Background()
	r := &agentResource{}
	config := `{"name":"a","model":"","instructions":"hi"}`
	withTool := `{"name":"a","model":"","instructions":"hi","tools":[{"type":"custom","id":"t"}],"skills":[]}`
	for name, tc := range map[string]struct {
		found bool
		after string
		want  string
	}{
		"added in n8n":             {true, config, `"tools"`},
		"removed by configuration": {false, config, ""},
		"kept":                     {true, withTool, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var req fwresource.ModifyPlanRequest
			newPrivate(&req.Private)
			if diags := saveAgentCopy(ctx, req.Private, agentCopy{Found: tc.found}); diags.HasError() {
				t.Fatal(diags)
			}
			req.State = tfsdk.State(configOnly(t, r, agentModel{Config: types.StringValue(withTool)}))
			req.Plan = tfsdk.Plan(configOnly(t, r, agentModel{Config: types.StringValue(tc.after)}))
			resp := fwresource.ModifyPlanResponse{Plan: req.Plan}
			r.ModifyPlan(ctx, req, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			got := warnings(resp.Diagnostics)
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) || strings.Contains(got, "skills") {
				t.Errorf("warnings = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAgent_isCreatedInTheConfiguredProject(t *testing.T) {
	c, calls := fakeServer(t, map[string]string{"POST /agents": `{"id":"A","name":"a","projectId":"P"}`})
	r := &agentResource{client: c}
	plan := tfsdk.Plan(configOnly(t, r, agentModel{
		Config: types.StringValue(`{"name":"a","model":"","instructions":"hi"}`), ProjectID: types.StringValue("P"),
	}))
	resp := fwresource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
	newPrivate(&resp.Private)
	r.Create(context.Background(), fwresource.CreateRequest{Plan: plan}, &resp)
	if !strings.Contains(calls(), `"projectId":"P"`) {
		t.Errorf("the project is not in the request: %s\n%v", calls(), resp.Diagnostics)
	}
}
