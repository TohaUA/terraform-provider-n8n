package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

var testAccFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"n8n": providerserver.NewProtocol6WithError(New("test")()),
}

func testAccPreCheck(t *testing.T) {
	t.Helper()
	for _, name := range []string{"N8N_BASE_URL", "N8N_API_KEY"} {
		if os.Getenv(name) == "" {
			t.Fatalf("%s must be set for acceptance tests; run them with `task test`", name)
		}
	}
}

func testAccClient(t *testing.T) *client.Client {
	t.Helper()
	testAccPreCheck(t)
	c, err := client.New(client.Config{BaseURL: os.Getenv("N8N_BASE_URL"), APIKey: os.Getenv("N8N_API_KEY"), UserAgent: "tfacc"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// n8n limits tag names to 24 characters.
func randName() string { return "tfacc-" + acctest.RandString(12) }

// checkDestroyed fails if get still finds a resource of the type.
func checkDestroyed(resourceType string, get func(context.Context, *terraform.InstanceState) error) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for address, rs := range s.RootModule().Resources {
			if rs.Type != resourceType {
				continue
			}
			if err := get(context.Background(), rs.Primary); !client.IsNotFound(err) {
				return fmt.Errorf("%s still exists in n8n (err = %w)", address, err)
			}
		}
		return nil
	}
}

func schemaOf(r fwresource.Resource) schema.Schema {
	var resp fwresource.SchemaResponse
	r.Schema(context.Background(), fwresource.SchemaRequest{}, &resp)
	return resp.Schema
}

func expectUpdate(address string) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}
}

type planCheckFunc func(context.Context) error

func (f planCheckFunc) CheckPlan(ctx context.Context, _ plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	resp.Error = f(ctx)
}

// configOnly turns a model that holds just the configured values into a config.
func configOnly(t *testing.T, r fwresource.Resource, model any) tfsdk.Config {
	t.Helper()
	s := tfsdk.State{Schema: schemaOf(r)}
	if diags := s.Set(context.Background(), model); diags.HasError() {
		t.Fatal(diags)
	}
	return tfsdk.Config(s)
}

func TestProvider_Schema(t *testing.T) {
	server, err := testAccFactories["n8n"]()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s", d.Summary, d.Detail)
	}
	if _, ok := resp.ResourceSchemas["n8n_tag"]; !ok {
		t.Error("n8n_tag is not registered")
	}
}

func TestAccProvider_missingKey(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test")
	}
	testAccPreCheck(t)
	t.Setenv("N8N_API_KEY", "")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFactories,
		Steps: []resource.TestStep{{
			Config:      `resource "n8n_tag" "t" { name = "tfacc-never" }`,
			ExpectError: regexp.MustCompile(`N8N_API_KEY`),
		}},
	})
}
