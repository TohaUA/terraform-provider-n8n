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

const cred = "n8n_credential.c"

func credentialConfig(name, password string, version int, extra string) string {
	return fmt.Sprintf(`
resource "n8n_credential" "c" {
  name            = %q
  type            = "httpBasicAuth"
  data_wo         = jsonencode({ user = "tfacc", password = %q })
  data_wo_version = %d
  %s
}
`, name, password, version, extra)
}

func credentialTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, rs := range s.RootModule().Resources {
				if rs.Type != "n8n_credential" {
					continue
				}
				if _, err := testAccClient(t).GetCredential(context.Background(), rs.Primary.ID); !client.IsNotFound(err) {
					return fmt.Errorf("credential %s still exists (err = %w)", rs.Primary.ID, err)
				}
			}
			return nil
		},
		Steps: steps,
	})
}

func TestAccCredential_basic(t *testing.T) {
	name := randName()
	sameID := statecheck.CompareValue(compare.ValuesSame())
	credentialTest(t,
		resource.TestStep{
			Config: credentialConfig(name, "first-secret", 1, `description = "d"`),
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(cred, tfjsonpath.New("id")),
				statecheck.ExpectKnownValue(cred, tfjsonpath.New("project_id"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue(cred, tfjsonpath.New("data_wo"), knownvalue.Null()),
			},
			Check: func(s *terraform.State) error {
				for k, v := range s.RootModule().Resources[cred].Primary.Attributes {
					if strings.Contains(v, "first-secret") {
						return fmt.Errorf("the secret is in state under %q", k)
					}
				}
				return nil
			},
		},
		resource.TestStep{Config: credentialConfig(name, "first-secret", 1, `description = "d"`), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: credentialConfig(name+"b", "first-secret", 1, ""),
			ConfigStateChecks: []statecheck.StateCheck{
				sameID.AddStateValue(cred, tfjsonpath.New("id")),
				statecheck.ExpectKnownValue(cred, tfjsonpath.New("name"), knownvalue.StringExact(name+"b")),
			},
		},
		resource.TestStep{Config: credentialConfig(name+"b", "first-secret", 1, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: cred, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"data_wo_version"}},
	)
}

func TestAccCredential_dataIsSentOnlyOnVersionChange(t *testing.T) {
	provider, patches := recordingProxy(t)
	name := randName()
	credentialTest(t,
		resource.TestStep{Config: provider + credentialConfig(name, "one", 1, "")},
		// A changed secret alone is invisible to Terraform by design.
		resource.TestStep{Config: provider + credentialConfig(name, "two", 1, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: provider + credentialConfig(name+"b", "two", 1, ""),
			Check: func(*terraform.State) error {
				got := patches()
				if len(got) != 1 || got[0]["data"] != nil || got[0]["name"] != name+"b" {
					return fmt.Errorf("rename sent %v", got)
				}
				return nil
			},
		},
		resource.TestStep{
			Config: provider + credentialConfig(name+"b", "two", 2, ""),
			Check: func(*terraform.State) error {
				got := patches()
				if len(got) != 2 {
					return fmt.Errorf("got %d PATCH requests, want 2", len(got))
				}
				data, _ := got[1]["data"].(map[string]any)
				if data["password"] != "two" || got[1]["isPartialData"] != false {
					return fmt.Errorf("version change sent %v", got[1])
				}
				return nil
			},
		},
	)
}

func TestAccCredential_invalid(t *testing.T) {
	cfg := func(typ, data string) string {
		return fmt.Sprintf("resource \"n8n_credential\" \"c\" {\n  name = \"tfacc-invalid\"\n  type = %q\n  data_wo = %q\n}\n", typ, data)
	}
	credentialTest(t,
		resource.TestStep{Config: cfg("httpBasicAuth", `{"nope":1}`), ExpectError: regexp.MustCompile(`nope`)},
		resource.TestStep{Config: cfg("noSuchType", `{}`), ExpectError: regexp.MustCompile(`not a\s+known\s+type`)},
		resource.TestStep{Config: cfg("httpBasicAuth", `[]`), PlanOnly: true, ExpectError: regexp.MustCompile(`JSON\s+object`)},
	)
}

func TestAccCredential_blankDescription(t *testing.T) {
	var steps []resource.TestStep
	for _, blank := range []string{`""`, `"  "`, `"\t\n"`, `"\u00a0"`} {
		steps = append(steps, resource.TestStep{
			Config:      credentialConfig(randName(), "p", 1, "description = "+blank),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`must\s+not\s+be\s+blank`),
		})
	}
	credentialTest(t, steps...)
}

func TestAccCredential_disappears(t *testing.T) {
	cfg := credentialConfig(randName(), "s", 1, "")
	credentialTest(t,
		resource.TestStep{
			Config: cfg,
			Check: func(s *terraform.State) error {
				id, err := resourceID(s, cred)
				if err != nil {
					return err
				}
				return testAccClient(t).DeleteCredential(context.Background(), id)
			},
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
	)
}
