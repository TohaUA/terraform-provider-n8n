package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const (
	pkg = "n8n_community_package.p"
	// One of the packages that n8n has verified, so a default instance installs it.
	testPackage = "n8n-nodes-ticktick"
)

func packageConfig(name, version string) string {
	return fmt.Sprintf(`
resource "n8n_community_package" "p" {
  name    = %q
  version = %q
}
`, name, version)
}

// packageTest does not run in parallel, because the tests share one package.
func packageTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, rs := range s.RootModule().Resources {
				if rs.Type != "n8n_community_package" {
					continue
				}
				name := rs.Primary.Attributes["name"]
				if _, err := testAccClient(t).GetPackage(context.Background(), name); !client.IsNotFound(err) {
					return fmt.Errorf("package %s is still installed (err = %w)", name, err)
				}
			}
			return nil
		},
		Steps: steps,
	})
}

func installedVersion(t *testing.T, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		p, err := testAccClient(t).GetPackage(context.Background(), testPackage)
		if err != nil {
			return err
		}
		if p.InstalledVersion != want {
			return fmt.Errorf("n8n has version %s, want %s", p.InstalledVersion, want)
		}
		return nil
	}
}

func TestAccCommunityPackage_basic(t *testing.T) {
	inPlace := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(pkg, plancheck.ResourceActionUpdate)}}
	packageTest(t,
		resource.TestStep{
			Config: packageConfig(testPackage, "2.2.0"),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(pkg, tfjsonpath.New("name"), knownvalue.StringExact("n8n-nodes-ticktick")),
				statecheck.ExpectKnownValue(pkg, tfjsonpath.New("version"), knownvalue.StringExact("2.2.0")),
			},
			Check: installedVersion(t, "2.2.0"),
		},
		resource.TestStep{Config: packageConfig(testPackage, "2.2.0"), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: packageConfig(testPackage, "2.2.2"), ConfigPlanChecks: inPlace, Check: installedVersion(t, "2.2.2")},
		resource.TestStep{Config: packageConfig(testPackage, "2.2.0"), ConfigPlanChecks: inPlace, Check: installedVersion(t, "2.2.0")},
		resource.TestStep{
			ResourceName: pkg, ImportState: true, ImportStateId: "n8n-nodes-ticktick",
			ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name",
		},
	)
}

func TestAccCommunityPackage_alreadyInstalled(t *testing.T) {
	packageTest(t, resource.TestStep{
		PreConfig: func() {
			c := testAccClient(t)
			if err := c.InstallPackage(context.Background(), testPackage, "2.2.0"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := installedVersion(t, "2.2.0")(nil); err != nil {
					t.Errorf("the refused create changed the package: %v", err)
				}
				if err := c.UninstallPackage(context.Background(), testPackage); err != nil && !client.IsNotFound(err) {
					t.Error(err)
				}
			})
		},
		Config:      packageConfig(testPackage, "2.2.2"),
		ExpectError: regexp.MustCompile(`terraform\s+import`),
	})
}

func TestAccCommunityPackage_unverified(t *testing.T) {
	for name, config := range map[string]string{
		"package": packageConfig("n8n-nodes-"+randName(), "1.0.0"),
		"version": packageConfig(testPackage, "0.0.1"),
	} {
		t.Run(name, func(t *testing.T) {
			packageTest(t, resource.TestStep{Config: config, ExpectError: regexp.MustCompile(`N8N_UNVERIFIED_PACKAGES_ENABLED`)})
		})
	}
}

func TestAccCommunityPackage_invalidVersion(t *testing.T) {
	for _, version := range []string{"latest", "^1.0.0", "1.2", "v1.2.3", "1.2.3+build", ""} {
		t.Run(version, func(t *testing.T) {
			packageTest(t, resource.TestStep{
				Config: packageConfig(testPackage, version), PlanOnly: true,
				ExpectError: regexp.MustCompile(`exact\s+version`),
			})
		})
	}
}

func TestAccCommunityPackage_invalidName(t *testing.T) {
	for _, name := range []string{"axios", "n8n-nodes-a@1.0.0", "@scope/other", "n8n-nodes-a/../b"} {
		t.Run(name, func(t *testing.T) {
			packageTest(t, resource.TestStep{
				Config: packageConfig(name, "1.0.0"), PlanOnly: true,
				ExpectError: regexp.MustCompile(`npm\s+package\s+name`),
			})
		})
	}
}

func TestAccCommunityPackage_disappears(t *testing.T) {
	packageTest(t, resource.TestStep{
		Config: packageConfig(testPackage, "2.2.0"),
		Check: func(*terraform.State) error {
			return testAccClient(t).UninstallPackage(context.Background(), testPackage)
		},
		ExpectNonEmptyPlan: true,
	})
}

func TestCommunityPackage_warnsWhenNotLoaded(t *testing.T) {
	for body, warnings := range map[string]int{
		`[{"packageName":"n8n-nodes-a","installedVersion":"1.0.1","failedLoading":true}]`:  1,
		`[{"packageName":"n8n-nodes-a","installedVersion":"1.0.1","failedLoading":false}]`: 0,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Cleanup(srv.Close)
		c, err := client.New(client.Config{BaseURL: srv.URL, APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		r := &communityPackageResource{client: c}
		var schema fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &schema)
		state := tfsdk.State{Schema: schema.Schema}
		if diags := state.Set(ctx, communityPackageModel{types.StringValue("n8n-nodes-a"), types.StringValue("1.0.0")}); diags.HasError() {
			t.Fatal(diags)
		}
		resp := fwresource.ReadResponse{State: state}
		r.Read(ctx, fwresource.ReadRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != warnings {
			t.Errorf("%s: diagnostics = %v, want %d warning(s)", body, resp.Diagnostics, warnings)
		}
		var got communityPackageModel
		resp.State.Get(ctx, &got)
		if got.Version.ValueString() != "1.0.1" {
			t.Errorf("version = %s, want 1.0.1", got.Version)
		}
	}
}
