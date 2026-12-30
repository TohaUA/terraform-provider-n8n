package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const pref = "n8n_ai_preference.p"

func preferenceConfig(content, extra string) string {
	return fmt.Sprintf("resource \"n8n_ai_preference\" \"p\" {\n  content = %q\n  %s\n}\n", content, extra)
}

func preferenceTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: checkDestroyed("n8n_ai_preference", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetAIPreference(ctx, rs.ID)
			return err
		}),
		Steps: steps,
	})
}

func preferenceValue(attribute string, want knownvalue.Check) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(pref, tfjsonpath.New(attribute), want)
}

// withPreference runs f on the live object behind n8n_ai_preference.p.
func withPreference(t *testing.T, f func(context.Context, *client.Client, *client.AIPreference) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := resourceID(s, pref)
		if err != nil {
			return err
		}
		c := testAccClient(t)
		found, err := c.GetAIPreference(context.Background(), id)
		if err != nil {
			return err
		}
		return f(context.Background(), c, found)
	}
}

func TestAccAIPreference_basic(t *testing.T) {
	table := tableConfig(randName(), "", "a:string")
	for name, tc := range map[string]struct {
		config        string
		user, project knownvalue.Check
	}{
		"user":     {`scope = "user"`, knownvalue.NotNull(), knownvalue.Null()},
		"instance": {instanceWide, knownvalue.Null(), knownvalue.Null()},
		"project":  {ofProject, knownvalue.Null(), knownvalue.NotNull()},
	} {
		t.Run(name, func(t *testing.T) {
			// n8n keeps the text as it is, apart from the ends.
			first, second := randName()+" a  b\r\n\u00fc \U0001F680", randName()
			sameID := statecheck.CompareValue(compare.ValuesSame())
			cfg := func(content string) string {
				if name == "project" {
					return table + preferenceConfig(content, tc.config)
				}
				return preferenceConfig(content, tc.config)
			}
			preferenceTest(t,
				resource.TestStep{Config: cfg(first), ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue(pref, tfjsonpath.New("id")),
					preferenceValue("content", knownvalue.StringExact(first)),
					preferenceValue("user_id", tc.user),
					preferenceValue("project_id", tc.project),
				}},
				resource.TestStep{Config: cfg(first), ConfigPlanChecks: emptyPlan()},
				resource.TestStep{
					Config:            cfg(second),
					ConfigPlanChecks:  expectUpdate(pref),
					ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(pref, tfjsonpath.New("id"))},
					Check: withPreference(t, func(_ context.Context, _ *client.Client, p *client.AIPreference) error {
						if p.Content != second || p.Scope != name {
							return fmt.Errorf("preference in n8n = %+v", p)
						}
						return nil
					}),
				},
				resource.TestStep{Config: cfg(second), ConfigPlanChecks: emptyPlan()},
				resource.TestStep{ResourceName: pref, ImportState: true, ImportStateVerify: true},
			)
		})
	}
}

func TestAccAIPreference_move(t *testing.T) {
	content, other := randName(), randName()
	base := tableConfig(randName(), "", "a:string") + userConfig(randEmail(), "") +
		fmt.Sprintf("resource \"n8n_ai_preference\" \"mine\" {\n  content = %q\n  scope = \"user\"\n}\n", other)
	sameID := statecheck.CompareValue(compare.ValuesSame())
	step := func(extra, scope string) resource.TestStep {
		return resource.TestStep{
			Config:            base + preferenceConfig(content, extra),
			ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(pref, tfjsonpath.New("id"))},
			Check: withPreference(t, func(_ context.Context, _ *client.Client, p *client.AIPreference) error {
				if p.Scope != scope || (p.UserID != nil) != (scope == "user") || (p.ProjectID != nil) != (scope == "project") {
					return fmt.Errorf("preference in n8n = %+v, want scope %s", p, scope)
				}
				return nil
			}),
		}
	}
	const (
		mine   = "scope = \"user\"\n user_id = n8n_ai_preference.mine.user_id"
		theirs = "scope = \"user\"\n user_id = n8n_user.u.id"
	)
	preferenceTest(t,
		step(instanceWide, "instance"),
		step(ofProject, "project"),
		// n8n does not say who owns the API key, and needs the user for a move.
		resource.TestStep{Config: base + preferenceConfig(content, `scope = "user"`), ExpectError: regexp.MustCompile(`Set\s+user_id`)},
		step(mine, "user"),
		step(theirs, "user"),
		// Leaving user_id out keeps the user.
		resource.TestStep{Config: base + preferenceConfig(content, `scope = "user"`), ConfigPlanChecks: emptyPlan()},
		step(instanceWide, "instance"),
		resource.TestStep{Config: base + preferenceConfig(content, instanceWide), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccAIPreference_duplicate(t *testing.T) {
	content := randName()
	preferenceTest(t, resource.TestStep{
		Config: preferenceConfig(content, `scope = "user"`) + fmt.Sprintf(`
			resource "n8n_ai_preference" "dup" {
			  content    = %q
			  scope      = "user"
			  depends_on = [n8n_ai_preference.p]
			}`, content),
		ExpectError: regexp.MustCompile(`same\s+text`),
	})
}

func TestAccAIPreference_invalid(t *testing.T) {
	const uuid = "0f8fad5b-d9cb-469f-a165-70867728950e"
	var steps []resource.TestStep
	for _, tc := range []struct{ content, extra, want string }{
		{" ", instanceWide, `start or end with`},
		{"", instanceWide, `start or end with`},
		{"text\n", instanceWide, `start or end with`},
		{strings.Repeat("x", 2001), instanceWide, `at most 2000`},
		{strings.Repeat("\U0001F680", 1001), instanceWide, `at most 2000`},
		{"x", `scope = "global"`, `scope value must be one of`},
		{"x", `scope = "project"`, `project_id is required`},
		{"x", instanceWide + "\n project_id = \"P\"", `project_id belongs to`},
		{"x", "scope = \"user\"\n project_id = \"P\"", `project_id belongs to`},
		{"x", instanceWide + "\n user_id = \"" + uuid + "\"", `user_id belongs to`},
		{"x", "scope = \"project\"\n project_id = \"P\"\n user_id = \"" + uuid + "\"", `user_id belongs to`},
		{"x", "scope = \"user\"\n user_id = \"owner@example.com\"", `must be the ID of a user`},
	} {
		steps = append(steps, resource.TestStep{
			Config: preferenceConfig(tc.content, tc.extra), PlanOnly: true,
			ExpectError: regexp.MustCompile(strings.ReplaceAll(tc.want, " ", `\s+`)),
		})
	}
	preferenceTest(t, steps...)
}

func TestAccAIPreference_disappears(t *testing.T) {
	cfg := preferenceConfig(randName(), `scope = "user"`)
	preferenceTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withPreference(t, func(ctx context.Context, c *client.Client, p *client.AIPreference) error {
				return c.DeleteAIPreference(ctx, p.ID)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}
