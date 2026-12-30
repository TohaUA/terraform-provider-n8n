package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const usr = "n8n_user.u"

func randEmail() string { return randName() + "@example.com" }

func userConfig(email, extra string) string {
	return fmt.Sprintf("resource \"n8n_user\" \"u\" {\n  email = %q\n  %s\n}\n", email, extra)
}

func userTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, rs := range s.RootModule().Resources {
				if rs.Type != "n8n_user" {
					continue
				}
				if _, err := testAccClient(t).GetUser(context.Background(), rs.Primary.ID); !client.IsNotFound(err) {
					return fmt.Errorf("user %s still exists (err = %w)", rs.Primary.ID, err)
				}
			}
			return nil
		},
		Steps: steps,
	})
}

func userValue(attribute, want string) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(usr, tfjsonpath.New(attribute), knownvalue.StringExact(want))
}

func TestAccUser_basic(t *testing.T) {
	email := randEmail()
	userTest(t,
		resource.TestStep{
			Config: userConfig(email, ""),
			ConfigStateChecks: []statecheck.StateCheck{
				userValue("email", email),
				userValue("role", "global:member"),
				statecheck.ExpectKnownValue(usr, tfjsonpath.New("is_pending"), knownvalue.Bool(true)),
			},
		},
		resource.TestStep{Config: userConfig(email, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: usr, ImportState: true, ImportStateVerify: true},
		resource.TestStep{ResourceName: usr, ImportState: true, ImportStateVerify: true, ImportStateId: email},
		resource.TestStep{
			Config:           userConfig(email, `transfer_to_project_id = "P1"`),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(usr, plancheck.ResourceActionUpdate)}},
		},
		resource.TestStep{Config: userConfig(email, "")},
	)
}

func TestAccUser_chatUser(t *testing.T) {
	cfg := userConfig(randEmail(), `role = "global:chatUser"`)
	userTest(t,
		resource.TestStep{
			Config: cfg,
			Check: func(s *terraform.State) error {
				id, err := resourceID(s, usr)
				if err != nil {
					return err
				}
				u, err := testAccClient(t).GetUser(context.Background(), id)
				if err != nil {
					return err
				}
				if u.Role != "global:chatUser" {
					return fmt.Errorf("role in n8n = %s", u.Role)
				}
				return nil
			},
		},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccUser_existingIsRefused(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test")
	}
	ctx, c, email := context.Background(), testAccClient(t), randEmail()
	existing, err := c.InviteUser(ctx, email, "global:chatUser")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.DeleteUser(ctx, existing.ID, ""); err != nil {
			t.Error(err)
		}
	})
	userTest(t,
		resource.TestStep{Config: userConfig(email, ""), ExpectError: regexp.MustCompile(`terraform\s+import`)},
		resource.TestStep{Config: userConfig(strings.ToUpper(email), ""), ExpectError: regexp.MustCompile(`terraform\s+import`)},
		resource.TestStep{Config: userConfig("owner@example.com", ""), ExpectError: regexp.MustCompile(`terraform\s+import`)},
	)
	after, err := c.GetUser(ctx, existing.ID)
	if err != nil || after.Role != "global:chatUser" {
		t.Errorf("the existing user changed: %+v, %v", after, err)
	}
}

// n8n reports success for both invites, so without a check two resources would
// own one account.
func TestAccUser_sameEmailTwice(t *testing.T) {
	email := randEmail()
	userTest(t, resource.TestStep{
		Config: userConfig(email, "") + fmt.Sprintf("resource \"n8n_user\" \"twin\" { email = %q }\n", strings.ToUpper(email)),
		// The refused twin leaves the other one in the state, which the test then destroys.
		ExpectError: regexp.MustCompile(`already\s+exists`),
	})
}

func TestAccUser_emailChangeIsAnError(t *testing.T) {
	email := randEmail()
	userTest(t,
		resource.TestStep{Config: userConfig(email, "")},
		resource.TestStep{Config: userConfig("x"+email, ""), PlanOnly: true, ExpectError: regexp.MustCompile(`email\s+cannot\s+be\s+changed`)},
	)
}

func TestAccUser_unknownEmailChangeIsAnError(t *testing.T) {
	cfg := func(name string) string {
		return fmt.Sprintf(`
resource "terraform_data" "name" { input = %q }
resource "n8n_user" "u" { email = "${terraform_data.name.output}@example.com" }
`, name)
	}
	name := randName()
	userTest(t,
		resource.TestStep{Config: cfg(name)},
		resource.TestStep{Config: cfg("x" + name), ExpectError: regexp.MustCompile(`email\s+cannot\s+be\s+changed`)},
	)
}

func TestAccUser_roleChangeIsAnError(t *testing.T) {
	email := randEmail()
	userTest(t,
		resource.TestStep{Config: userConfig(email, "")},
		resource.TestStep{
			Config: userConfig(email, `role = "global:chatUser"`), PlanOnly: true,
			ExpectError: regexp.MustCompile(`role\s+cannot\s+be\s+changed`),
		},
	)
}

// A licensed owner can promote the user in n8n. The configuration cannot say
// so, and ignore_changes is the way out that the error names.
func TestAccUser_promotedOutside(t *testing.T) {
	provider := interceptingProxy(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || strings.Contains(r.URL.Path, "@") {
			return false
		}
		return rewriteAnswer(t, w, r, func(v any) { v.(map[string]any)["role"] = "global:admin" })
	})
	email := randEmail()
	ignoring := provider + userConfig(email, "lifecycle { ignore_changes = [role] }")
	userTest(t,
		resource.TestStep{Config: provider + userConfig(email, ""), ExpectError: regexp.MustCompile(`ignore_changes`)},
		resource.TestStep{Config: ignoring, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccUser_invalid(t *testing.T) {
	for name, tc := range map[string]struct{ email, extra, want string }{
		"admin":            {"tfacc-x@example.com", `role = "global:admin"`, `one\s+of`},
		"no address":       {"tfacc-x", "", `email\s+address`},
		"an ID":            {"763d6e78-7ca4-4170-a633-8f283b1e41b1", "", `email\s+address`},
		"personal project": {"tfacc-x@example.com", `transfer_to_project_id = "personal"`, `none\s+of`},
	} {
		t.Run(name, func(t *testing.T) {
			userTest(t, resource.TestStep{Config: userConfig(tc.email, tc.extra), PlanOnly: true, ExpectError: regexp.MustCompile(tc.want)})
		})
	}
}

func TestAccUser_emailCaseIsIgnored(t *testing.T) {
	lower := randEmail()
	mixed := strings.Replace(lower, "tfacc", "TfAcc", 1)
	userTest(t,
		resource.TestStep{Config: userConfig(mixed, ""), ConfigStateChecks: []statecheck.StateCheck{userValue("email", mixed)}},
		resource.TestStep{Config: userConfig(mixed, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: userConfig(lower, ""), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccUser_transferOnDelete(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	provider := interceptingProxy(t, func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/users/") {
			mu.Lock()
			sent = append(sent, r.URL.Query().Get("transferId"))
			mu.Unlock()
		}
		return false
	})
	email := randEmail()
	holder := provider + credentialConfig(randName(), "s", 1, "")
	var projectID string
	userTest(t,
		resource.TestStep{
			Config: holder + userConfig(email, `transfer_to_project_id = "missing"`),
			Check: func(s *terraform.State) error {
				projectID = s.RootModule().Resources[cred].Primary.Attributes["project_id"]
				return nil
			},
		},
		// n8n answers 404 here, although the user still exists.
		resource.TestStep{Config: holder, ExpectError: regexp.MustCompile(`transferee\s+project`)},
		resource.TestStep{Config: holder + userConfig(email, "transfer_to_project_id = n8n_credential.c.project_id")},
		resource.TestStep{
			Config: holder,
			Check: func(*terraform.State) error {
				mu.Lock()
				defer mu.Unlock()
				if len(sent) != 2 || sent[0] != "missing" || sent[1] != projectID || projectID == "" {
					return fmt.Errorf("transferId = %q, want missing and %q", sent, projectID)
				}
				if _, err := testAccClient(t).GetUser(context.Background(), email); !client.IsNotFound(err) {
					return fmt.Errorf("the user still exists (err = %w)", err)
				}
				return nil
			},
		},
	)
}

func TestAccUser_disappears(t *testing.T) {
	cfg := userConfig(randEmail(), "")
	userTest(t,
		resource.TestStep{
			Config: cfg,
			Check: func(s *terraform.State) error {
				id, err := resourceID(s, usr)
				if err != nil {
					return err
				}
				return testAccClient(t).DeleteUser(context.Background(), id, "")
			},
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
	)
}

// rewriteAnswer forwards the request to n8n and lets edit change the answer.
func rewriteAnswer(t *testing.T, w http.ResponseWriter, r *http.Request, edit func(any)) bool {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, os.Getenv("N8N_BASE_URL")+r.URL.RequestURI(), r.Body)
	if err != nil {
		t.Error(err)
		return false
	}
	req.Header = r.Header.Clone()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return false
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Error(err)
	}
	var v any
	if res.StatusCode < 300 && json.Unmarshal(b, &v) == nil {
		edit(v)
		b, _ = json.Marshal(v)
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, bytes.NewReader(b))
	return true
}

func isInvite(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v1/users"
}

func TestAccUser_inviteLinkNotInState(t *testing.T) {
	var link string
	provider := interceptingProxy(t, func(w http.ResponseWriter, r *http.Request) bool {
		return isInvite(r) && rewriteAnswer(t, w, r, func(v any) {
			link, _ = v.([]any)[0].(map[string]any)["user"].(map[string]any)["inviteAcceptUrl"].(string)
		})
	})
	userTest(t, resource.TestStep{
		Config: provider + userConfig(randEmail(), ""),
		Check: func(s *terraform.State) error {
			_, token, ok := strings.Cut(link, "token=")
			if !ok || token == "" {
				return fmt.Errorf("n8n sent no invite link, so this test proves nothing")
			}
			b, err := json.Marshal(s)
			if err != nil {
				return err
			}
			if !bytes.Contains(b, []byte("is_pending")) {
				return fmt.Errorf("the user is not in the state")
			}
			if bytes.Contains(b, []byte(token)) || bytes.Contains(b, []byte("signup")) {
				return fmt.Errorf("the invite link is in the state")
			}
			return nil
		},
	})
}

// The account exists even if the mail server refused the invite. A tainted
// resource would delete it on the next apply.
func TestAccUser_failedMailKeepsTheUser(t *testing.T) {
	provider := interceptingProxy(t, func(w http.ResponseWriter, r *http.Request) bool {
		return isInvite(r) && rewriteAnswer(t, w, r, func(v any) {
			v.([]any)[0].(map[string]any)["error"] = "mail server is down"
		})
	})
	cfg := provider + userConfig(randEmail(), "")
	userTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestUser_destroyWarnsWithoutTransfer(t *testing.T) {
	ctx := context.Background()
	r := &userResource{}
	var s fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &s)
	typ := s.Schema.Type().TerraformType(ctx)
	for name, tc := range map[string]struct {
		project  any
		warnings int
	}{"no project": {nil, 1}, "project": {"P1", 0}} {
		state := tftypes.NewValue(typ, map[string]tftypes.Value{
			"id":                     tftypes.NewValue(tftypes.String, "u1"),
			"email":                  tftypes.NewValue(tftypes.String, "a@example.com"),
			"role":                   tftypes.NewValue(tftypes.String, "global:member"),
			"is_pending":             tftypes.NewValue(tftypes.Bool, false),
			"transfer_to_project_id": tftypes.NewValue(tftypes.String, tc.project),
		})
		var resp fwresource.ModifyPlanResponse
		r.ModifyPlan(ctx, fwresource.ModifyPlanRequest{
			State: tfsdk.State{Schema: s.Schema, Raw: state},
			Plan:  tfsdk.Plan{Schema: s.Schema, Raw: tftypes.NewValue(typ, nil)},
		}, &resp)
		if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != tc.warnings {
			t.Errorf("%s: diagnostics = %v, want %d warning(s)", name, resp.Diagnostics, tc.warnings)
			continue
		}
		if tc.warnings > 0 && !strings.Contains(resp.Diagnostics[0].Detail(), "workflows and credentials") {
			t.Errorf("%s: detail = %s", name, resp.Diagnostics[0].Detail())
		}
	}
}
