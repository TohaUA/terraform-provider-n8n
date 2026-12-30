package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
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

const (
	skl          = "n8n_skill.s"
	instanceWide = `scope = "instance"`
	// ofProject places an object in the personal project, which only another
	// object reveals the ID of.
	ofProject = "scope = \"project\"\n  project_id = n8n_data_table.t.project_id"
)

func skillConfig(name, instructions, extra string) string {
	return fmt.Sprintf("resource \"n8n_skill\" \"s\" {\n  name = %q\n  description = \"Used by tests\"\n  instructions = %s\n  %s\n}\n", name, instructions, extra)
}

func skillTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: checkDestroyed("n8n_skill", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetSkill(ctx, rs.ID)
			return err
		}),
		Steps: steps,
	})
}

// withSkill runs f on the live object behind n8n_skill.s.
func withSkill(t *testing.T, f func(context.Context, *client.Client, *client.Skill) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := resourceID(s, skl)
		if err != nil {
			return err
		}
		c := testAccClient(t)
		found, err := c.GetSkill(context.Background(), id)
		if err != nil {
			return err
		}
		return f(context.Background(), c, found)
	}
}

// remoteReferences compares the files in n8n, written as path=content.
func remoteReferences(t *testing.T, want ...string) resource.TestCheckFunc {
	return withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
		var got []string
		for _, r := range s.References {
			got = append(got, fmt.Sprintf("%s=%s,%t", r.Path, r.Content, r.IsBinary))
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("references in n8n = %q, want %q", got, want)
		}
		return nil
	})
}

func inPlace(address string) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}
}

func TestAccSkill_basic(t *testing.T) {
	name := randName()
	sameID := statecheck.CompareValue(compare.ValuesSame())
	value := func(attribute string, want knownvalue.Check) statecheck.StateCheck {
		return statecheck.ExpectKnownValue(skl, tfjsonpath.New(attribute), want)
	}
	first := skillConfig(name, `"one"`, instanceWide)
	second := skillConfig(name+"-new", `"two"`, instanceWide+`
		available_to_assistant = true
		available_to_mcp       = true
		references = {
		  "b.txt"      = { content = "b" }
		  "docs/a.txt" = { content = "" }
		}`)
	third := skillConfig(name+"-new", `"two"`, instanceWide+`
		references = { "b.txt" = { content = "changed" } }`)
	skillTest(t,
		resource.TestStep{Config: first, ConfigStateChecks: []statecheck.StateCheck{
			sameID.AddStateValue(skl, tfjsonpath.New("id")),
			value("source", knownvalue.StringExact("api")),
			value("available_to_assistant", knownvalue.Bool(false)),
			value("available_to_mcp", knownvalue.Bool(false)),
			value("references", knownvalue.Null()),
		}},
		resource.TestStep{Config: first, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: skl, ImportState: true, ImportStateVerify: true},
		resource.TestStep{
			Config:            second,
			ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(skl, tfjsonpath.New("id"))},
			Check: resource.ComposeTestCheckFunc(
				remoteReferences(t, "b.txt=b,false", "docs/a.txt=,false"),
				withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
					if s.Name != name+"-new" || s.Instructions != "two" || !s.AvailableToAssistant || !s.AvailableToMCP {
						return fmt.Errorf("skill in n8n = %+v", s)
					}
					return nil
				}),
			),
		},
		resource.TestStep{Config: second, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: skl, ImportState: true, ImportStateVerify: true},
		resource.TestStep{Config: third, Check: remoteReferences(t, "b.txt=changed,false")},
		resource.TestStep{Config: first, Check: remoteReferences(t)},
		resource.TestStep{Config: first, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccSkill_noReferences(t *testing.T) {
	cfg := skillConfig(randName(), `"x"`, instanceWide+"\n references = {}")
	skillTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

// A file added in n8n would be removed by the next update, so the plan has to show it.
func TestAccSkill_fileAddedInUI(t *testing.T) {
	cfg := skillConfig(randName(), `"x"`, instanceWide)
	skillTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withSkill(t, func(ctx context.Context, c *client.Client, s *client.Skill) error {
				s.References = []client.SkillReference{{Path: "theirs.md", Content: "text"}}
				_, err := c.UpdateSkill(ctx, s.ID, *s)
				return err
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			RefreshState: true,
			RefreshPlanChecks: resource.RefreshPlanChecks{PostRefresh: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(skl, plancheck.ResourceActionUpdate),
			}},
			Check:              resource.TestCheckResourceAttr(skl, "references.theirs.md.content", "text"),
			ExpectNonEmptyPlan: true,
		},
	)
}

func TestAccSkill_fileContent(t *testing.T) {
	name, dir := randName(), t.TempDir()
	const decomposed = "Cafe\u0301"
	for file, content := range map[string]string{
		"crlf.md": "\ufeff# Title\r\n\r\n\u00fcber \u2014 \U0001F680 " + decomposed + "\r\n\r\n",
		"lf.md":   "\n  indented\ttext \n\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := func(extra string) string {
		return skillConfig(name, fmt.Sprintf("file(%q)", filepath.Join(dir, "crlf.md")), instanceWide+extra+
			fmt.Sprintf("\n references = { \"lf.md\" = { content = file(%q) } }", filepath.Join(dir, "lf.md")))
	}
	skillTest(t,
		resource.TestStep{
			Config: cfg(""),
			Check: withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
				// Terraform composes characters by itself; everything else has to stay.
				if want := "\ufeff# Title\r\n\r\n\u00fcber \u2014 \U0001F680 Caf\u00e9\r\n\r\n"; s.Instructions != want {
					return fmt.Errorf("instructions in n8n = %q, want %q", s.Instructions, want)
				}
				if want := "\n  indented\ttext \n\n"; s.References[0].Content != want {
					return fmt.Errorf("reference in n8n = %q, want %q", s.References[0].Content, want)
				}
				return nil
			}),
		},
		resource.TestStep{Config: cfg(""), ConfigPlanChecks: emptyPlan()},
		// Text pasted into n8n on a Mac is often decomposed. Terraform cannot see
		// the difference, and it must not get in the way of an update either.
		resource.TestStep{
			Config: cfg(""),
			Check: withSkill(t, func(ctx context.Context, c *client.Client, s *client.Skill) error {
				s.Instructions = strings.ReplaceAll(s.Instructions, "Caf\u00e9", decomposed)
				_, err := c.UpdateSkill(ctx, s.ID, *s)
				return err
			}),
		},
		resource.TestStep{Config: cfg(""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: cfg("\n available_to_mcp = true")},
	)
}

func TestAccSkill_binaryReference(t *testing.T) {
	name := randName()
	binary := skillConfig(name, `"x"`, instanceWide+`
		references = { "logo.bin" = { content_base64 = "AP8Q" } }`)
	text := skillConfig(name, `"x"`, instanceWide+`
		references = { "logo.bin" = { content = "AP8Q" } }`)
	skillTest(t,
		resource.TestStep{Config: binary, Check: remoteReferences(t, "logo.bin=AP8Q,true")},
		resource.TestStep{Config: binary, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: skl, ImportState: true, ImportStateVerify: true},
		resource.TestStep{Config: text, ConfigPlanChecks: inPlace(skl), Check: remoteReferences(t, "logo.bin=AP8Q,false")},
		resource.TestStep{Config: text, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccSkill_move(t *testing.T) {
	name := randName()
	table := tableConfig(randName(), "", "a:string")
	sameID := statecheck.CompareValue(compare.ValuesSame())
	id := func() []statecheck.StateCheck {
		return []statecheck.StateCheck{sameID.AddStateValue(skl, tfjsonpath.New("id"))}
	}
	scope := func(want string, inProject bool) resource.TestCheckFunc {
		return withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
			if s.Scope != want || (s.ProjectID != nil) != inProject {
				return fmt.Errorf("skill in n8n = %+v, want scope %s", s, want)
			}
			return nil
		})
	}
	instance, project := table+skillConfig(name, `"x"`, instanceWide), table+skillConfig(name, `"x"`, ofProject)
	skillTest(t,
		resource.TestStep{Config: instance, ConfigStateChecks: id(), Check: scope("instance", false)},
		resource.TestStep{Config: project, ConfigPlanChecks: inPlace(skl), ConfigStateChecks: id(), Check: scope("project", true)},
		resource.TestStep{Config: project, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: skl, ImportState: true, ImportStateVerify: true},
		resource.TestStep{Config: instance, ConfigPlanChecks: inPlace(skl), ConfigStateChecks: id(), Check: scope("instance", false)},
	)
}

func TestAccSkill_nameTaken(t *testing.T) {
	name := randName()
	skillTest(t, resource.TestStep{
		Config: skillConfig(name, `"x"`, instanceWide) + fmt.Sprintf(`
			resource "n8n_skill" "dup" {
			  name         = %q
			  description  = "d"
			  instructions = "i"
			  scope        = "instance"
			  depends_on   = [n8n_skill.s]
			}`, strings.ToUpper(name)),
		ExpectError: regexp.MustCompile(`name is taken`),
	})
}

func TestAccSkill_invalid(t *testing.T) {
	valid := func(extra string) string { return skillConfig("tfacc-never", `"x"`, extra) }
	reference := func(path, body string) string {
		return valid(instanceWide + fmt.Sprintf("\n references = { %q = { %s } }", path, body))
	}
	const outside = `relative path of a file inside the skill's folder`
	var steps []resource.TestStep
	for _, tc := range []struct{ config, want string }{
		{valid(`scope = "project"`), `project_id is required`},
		{valid(instanceWide + "\n project_id = \"P\""), `project_id belongs to`},
		{valid(`scope = "user"`), `scope value must be one of`},
		{valid("scope = \"project\"\n project_id = \"personal\""), `none of`},
		{skillConfig(" tfacc-never", `"x"`, instanceWide), `start or end with`},
		{skillConfig(" ", `"x"`, instanceWide), `start or end with`},
		{skillConfig(strings.Repeat("x", 129), `"x"`, instanceWide), `at most 128`},
		// n8n counts such a character twice.
		{skillConfig(strings.Repeat("\U0001F680", 65), `"x"`, instanceWide), `at most 128`},
		{skillConfig("tfacc-never", `" \n"`, instanceWide), `must not be blank`},
		{skillConfig("tfacc-never", fmt.Sprintf("%q", strings.Repeat("x", 65537)), instanceWide), `at most 65536`},
		{strings.Replace(valid(instanceWide), "Used by tests", strings.Repeat("x", 1025), 1), `at most 1024`},
		{strings.Replace(valid(instanceWide), "Used by tests", "", 1), `at least 1`},
		{reference("../a", `content = "x"`), outside},
		{reference("/a", `content = "x"`), outside},
		{reference("a//b", `content = "x"`), outside},
		{reference("C:/a", `content = "x"`), outside},
		{reference(`a\b`, `content = "x"`), outside},
		{reference("Skill.MD", `content = "x"`), outside},
		{reference("a", ``), `one \(and only one\)`},
		{reference("a", `content = "x", content_base64 = "eA=="`), `one \(and only one\)`},
		{reference("a", `content_base64 = "not base64"`), `must be base64`},
	} {
		steps = append(steps, resource.TestStep{
			Config: tc.config, PlanOnly: true,
			// Terraform wraps long messages.
			ExpectError: regexp.MustCompile(strings.ReplaceAll(tc.want, " ", `\s+`)),
		})
	}
	skillTest(t, steps...)
}

// callAPI is for objects that have no client yet.
func callAPI(method, path, body string) (map[string]any, error) {
	req, err := http.NewRequest(method, os.Getenv("N8N_BASE_URL")+"/api/v1"+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-N8N-API-KEY", os.Getenv("N8N_API_KEY"))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, b)
	}
	var out map[string]any
	return out, json.Unmarshal(b, &out)
}

func TestAccSkill_usedByAgent(t *testing.T) {
	agent := randName()
	var agentID string
	deleteAgent := func() {
		if agentID == "" {
			return
		}
		if _, err := callAPI(http.MethodDelete, "/agents/"+agentID, ""); err != nil {
			t.Error(err)
		}
		agentID = ""
	}
	t.Cleanup(deleteAgent)
	cfg := skillConfig(randName(), `"x"`, instanceWide)
	skillTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
				created, err := callAPI(http.MethodPost, "/agents", fmt.Sprintf(
					`{"name":%[1]q,"config":{"name":%[1]q,"model":"","instructions":"x","skills":[{"type":"skill","id":%[2]q}]}}`, agent, s.ID))
				if err == nil {
					agentID, _ = created["id"].(string)
				}
				return err
			}),
		},
		resource.TestStep{Config: cfg, Destroy: true, ExpectError: regexp.MustCompile(`used\s+by\s+` + agent)},
		// The skill is still in the state, so a later run can delete it.
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan(), Check: func(*terraform.State) error {
			deleteAgent()
			return nil
		}},
	)
}

// n8n keeps the source "github" after somebody stops the sync, and only n8n
// knows whether that happened. So its refusal is what counts.
func TestAccSkill_synced(t *testing.T) {
	var synced atomic.Bool
	synced.Store(true)
	refused := false
	provider := interceptingProxy(t, func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/skills") || r.Method == http.MethodDelete {
			return false
		}
		if r.Method == http.MethodPut && synced.Load() {
			refused = true
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"message":"\"a\" is synced from GitHub, so it is read-only in n8n. Change it in GitHub."}`)
			return true
		}
		return rewriteAnswer(t, w, r, func(v any) { v.(map[string]any)["source"] = "github" })
	})
	name := randName()
	cfg := func(instructions string) string { return provider + skillConfig(name, instructions, instanceWide) }
	skillTest(t,
		resource.TestStep{Config: cfg(`"one"`)},
		resource.TestStep{Config: cfg(`"two"`), ExpectError: regexp.MustCompile(`synced\s+from\s+GitHub[\s\S]*ignore_changes`)},
		resource.TestStep{
			Config:           cfg(`"one"`),
			ConfigPlanChecks: emptyPlan(),
			Check: func(*terraform.State) error {
				if !refused {
					return fmt.Errorf("n8n was not asked, so this test proves nothing")
				}
				synced.Store(false)
				return nil
			},
		},
		resource.TestStep{Config: cfg(`"two"`)},
	)
}

// Somebody edits the skill between plan and apply, which the plan did not show.
func TestAccSkill_conflict(t *testing.T) {
	name := randName()
	var id string
	edit := planCheckFunc(func() error {
		c := testAccClient(t)
		s, err := c.GetSkill(context.Background(), id)
		if err == nil {
			s.Instructions = "theirs"
			_, err = c.UpdateSkill(context.Background(), id, *s)
		}
		return err
	})
	skillTest(t,
		resource.TestStep{
			Config: skillConfig(name, `"one"`, instanceWide),
			Check: withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
				id = s.ID
				return nil
			}),
		},
		resource.TestStep{
			Config:           skillConfig(name, `"mine"`, instanceWide),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{edit}},
			ExpectError:      regexp.MustCompile(`changed\s+somewhere\s+else[\s\S]*plan\s+again`),
		},
		resource.TestStep{
			RefreshState: true,
			Check: withSkill(t, func(_ context.Context, _ *client.Client, s *client.Skill) error {
				if s.Instructions != "theirs" {
					return fmt.Errorf("the edit in n8n was overwritten with %q", s.Instructions)
				}
				return nil
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: skillConfig(name, `"mine"`, instanceWide)},
	)
}

type planCheckFunc func() error

func (f planCheckFunc) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	resp.Error = f()
}

func TestAccSkill_disappears(t *testing.T) {
	cfg := skillConfig(randName(), `"x"`, instanceWide)
	skillTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withSkill(t, func(ctx context.Context, c *client.Client, s *client.Skill) error {
				return c.DeleteSkill(ctx, s.ID)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}
