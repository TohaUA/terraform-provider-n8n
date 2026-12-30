package provider

import (
	"context"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const rateLimits = "n8n_rate_limit_settings.r"

// The limits stay far above what the other tests need.
func rateLimitConfig(body string) string {
	return "resource \"n8n_rate_limit_settings\" \"r\" {\n" + body + "\n}\n"
}

func rateLimitValue(attribute string, want knownvalue.Check) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(rateLimits, tfjsonpath.New(attribute), want)
}

func TestAccRateLimitSettings_basic(t *testing.T) {
	first := rateLimitConfig("enabled = true\nglobal_read_limit = 100000\nglobal_write_limit = 100000\nendpoint_read_limit = 100000\nendpoint_write_limit = 0")
	second := rateLimitConfig("enabled = false\nglobal_read_limit = 200000\nglobal_read_window_seconds = 120")
	settingsTest(t, client.SettingsRateLimits,
		resource.TestStep{
			PreConfig: changeSettings(t, client.SettingsRateLimits, "globalWriteWindowSeconds", 30),
			Config:    first,
			ConfigStateChecks: []statecheck.StateCheck{
				rateLimitValue("id", knownvalue.StringExact("settings")),
				rateLimitValue("enabled", knownvalue.Bool(true)),
				rateLimitValue("global_read_limit", knownvalue.Int64Exact(100000)),
				rateLimitValue("endpoint_write_limit", knownvalue.Int64Exact(0)),
				// Not configured, so it keeps what n8n had.
				rateLimitValue("global_write_window_seconds", knownvalue.Int64Exact(30)),
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				remoteSetting(t, client.SettingsRateLimits, "enabled", "true"),
				remoteSetting(t, client.SettingsRateLimits, "globalWriteWindowSeconds", "30"),
			),
		},
		resource.TestStep{Config: first, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: second,
			Check: resource.ComposeAggregateTestCheckFunc(
				remoteSetting(t, client.SettingsRateLimits, "enabled", "false"),
				remoteSetting(t, client.SettingsRateLimits, "globalReadLimit", "200000"),
				remoteSetting(t, client.SettingsRateLimits, "globalReadWindowSeconds", "120"),
				remoteSetting(t, client.SettingsRateLimits, "globalWriteLimit", "100000"),
			),
		},
		resource.TestStep{Config: second, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: rateLimits, ImportState: true, ImportStateId: "anything", ImportStateVerify: true},
		resource.TestStep{
			Config: `resource "n8n_tag" "t" { name = "` + randName() + `" }`,
			Check:  remoteSetting(t, client.SettingsRateLimits, "globalReadLimit", "200000"),
		},
	)
}

func TestAccRateLimitSettings_changedOutside(t *testing.T) {
	cfg := rateLimitConfig("global_read_limit = 100000")
	settingsTest(t, client.SettingsRateLimits,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			PreConfig: changeSettings(t, client.SettingsRateLimits, "globalReadLimit", 150000),
			Config:    cfg,
			Check:     remoteSetting(t, client.SettingsRateLimits, "globalReadLimit", "100000"),
		},
		// Somebody else's setting is not Terraform's business.
		resource.TestStep{
			PreConfig:        changeSettings(t, client.SettingsRateLimits, "endpointReadLimit", 150000),
			Config:           cfg,
			ConfigPlanChecks: emptyPlan(),
			Check:            remoteSetting(t, client.SettingsRateLimits, "endpointReadLimit", "150000"),
		},
	)
}

func TestAccRateLimitSettings_invalid(t *testing.T) {
	step := func(body, want string) resource.TestStep {
		return resource.TestStep{Config: rateLimitConfig(body), PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	settingsTest(t, client.SettingsRateLimits,
		step("enabled = true\nglobal_read_limit = 0\nglobal_write_limit = 0\nendpoint_read_limit = 0\nendpoint_write_limit = 0", `at\s+least\s+one\s+limit`),
		step("global_read_window_seconds = 0", `at\s+least\s+1`),
		step("global_read_limit = -1", `at\s+least\s+0`),
	)
}

const defaultRateLimits = `"enabled":false,"globalReadLimit":1200,"globalReadWindowSeconds":60,"globalWriteLimit":600,"globalWriteWindowSeconds":60,` +
	`"endpointReadLimit":1000,"endpointReadWindowSeconds":60,"endpointWriteLimit":500,"endpointWriteWindowSeconds":60`

// configOnly turns a model that holds just the configured values into a config.
func configOnly(t *testing.T, r fwresource.Resource, model any) tfsdk.Config {
	t.Helper()
	s := tfsdk.State{Schema: schemaOf(r)}
	if diags := s.Set(context.Background(), model); diags.HasError() {
		t.Fatal(diags)
	}
	return tfsdk.Config(s)
}

func planRateLimits(t *testing.T, envManaged string, cfg rateLimitModel) fwresource.ModifyPlanResponse {
	t.Helper()
	c, _ := fakeServer(t, map[string]string{"GET /settings/rate-limits": `{` + defaultRateLimits + `,"envManagedFields":[` + envManaged + `]}`})
	r := &rateLimitSettingsResource{client: c}
	config := configOnly(t, r, cfg)
	plan := tfsdk.Plan(config)
	resp := fwresource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(context.Background(), fwresource.ModifyPlanRequest{Config: config, Plan: plan, State: tfsdk.State{Schema: config.Schema}}, &resp)
	return resp
}

func TestRateLimitSettings_lowWriteLimitWarns(t *testing.T) {
	on := types.BoolValue(true)
	for name, tc := range map[string]struct {
		cfg  rateLimitModel
		want string
	}{
		"low write":           {rateLimitModel{Enabled: on, GlobalWriteLimit: types.Int64Value(5)}, "global_write_limit"},
		"low endpoint read":   {rateLimitModel{Enabled: on, EndpointReadLimit: types.Int64Value(59)}, "endpoint_read_limit"},
		"long window":         {rateLimitModel{Enabled: on, EndpointWriteWindowSeconds: types.Int64Value(86400)}, "endpoint_write_limit"},
		"few in a short time": {rateLimitModel{Enabled: on, GlobalWriteLimit: types.Int64Value(5), GlobalWriteWindowSeconds: types.Int64Value(1)}, ""},
		"no limit":            {rateLimitModel{Enabled: on, GlobalWriteLimit: types.Int64Value(0)}, ""},
		"not enabled":         {rateLimitModel{GlobalWriteLimit: types.Int64Value(5)}, ""},
		"known after apply":   {rateLimitModel{Enabled: on, GlobalWriteLimit: types.Int64Unknown()}, ""},
		"defaults":            {rateLimitModel{Enabled: on}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			diags := planRateLimits(t, "", tc.cfg).Diagnostics
			if diags.HasError() {
				t.Fatal(diags)
			}
			if tc.want == "" {
				if len(diags) != 0 {
					t.Errorf("unexpected warning: %v", diags)
				}
				return
			}
			if len(diags) != 1 || !strings.Contains(diags[0].Detail(), tc.want) {
				t.Errorf("diagnostics = %v, want one that names %s", diags, tc.want)
			}
		})
	}
}

func TestRateLimitSettings_envManaged(t *testing.T) {
	cfg := rateLimitModel{Enabled: types.BoolValue(false), GlobalReadLimit: types.Int64Value(100000)}
	diags := planRateLimits(t, `"enabled","globalReadLimit","globalWriteLimit"`, cfg).Diagnostics
	// enabled has the value that is in force, and globalWriteLimit is not configured.
	if len(diags) != 1 || !diags.HasError() {
		t.Fatalf("diagnostics = %v, want one error", diags)
	}
	for _, want := range []string{"global_read_limit", "environment variable", "1200"} {
		if !strings.Contains(diags[0].Summary()+diags[0].Detail(), want) {
			t.Errorf("%q is not in: %s", want, diags[0].Detail())
		}
	}
}

func TestRateLimitSettings_envManagedSincePlan(t *testing.T) {
	c := envManagedServer(t, `{`+defaultRateLimits+`}`, "Environment variables control these fields: enabled.")
	r := &rateLimitSettingsResource{client: c}
	config := configOnly(t, r, rateLimitModel{Enabled: types.BoolValue(true)})
	resp := fwresource.CreateResponse{State: tfsdk.State{Schema: config.Schema}}
	r.Create(context.Background(), fwresource.CreateRequest{Config: config, Plan: tfsdk.Plan(config)}, &resp)
	if len(resp.Diagnostics) != 1 || !strings.Contains(resp.Diagnostics[0].Detail(), "Keep the values that n8n has now") {
		t.Errorf("diagnostics = %v", resp.Diagnostics)
	}
}

// What changes between plan and apply is not in the plan, so it has to survive.
func TestRateLimitSettings_updateKeepsWhatIsNotConfigured(t *testing.T) {
	c, calls := fakeServer(t, map[string]string{
		"GET /settings/rate-limits": `{` + strings.Replace(defaultRateLimits, `"globalWriteLimit":600`, `"globalWriteLimit":777`, 1) + `}`,
		"PUT /settings/rate-limits": `{` + defaultRateLimits + `}`,
	})
	r := &rateLimitSettingsResource{client: c}
	config := configOnly(t, r, rateLimitModel{GlobalReadLimit: types.Int64Value(100000)})
	planned := configOnly(t, r, rateLimitModel{GlobalReadLimit: types.Int64Value(100000), GlobalWriteLimit: types.Int64Value(600)})
	resp := fwresource.UpdateResponse{State: tfsdk.State{Schema: config.Schema}}
	r.Update(context.Background(), fwresource.UpdateRequest{Config: config, Plan: tfsdk.Plan{Schema: config.Schema, Raw: planned.Raw}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := calls(); !strings.Contains(got, `"globalWriteLimit":777`) || !strings.Contains(got, `"globalReadLimit":100000`) {
		t.Errorf("the update sent:\n%s", got)
	}
}

func TestRateLimitSettings_destroyWarns(t *testing.T) {
	c, calls := fakeServer(t, nil)
	r := &rateLimitSettingsResource{client: c}
	config := configOnly(t, r, rateLimitModel{Enabled: types.BoolValue(true)})
	state := tfsdk.State(config)
	var resp fwresource.ModifyPlanResponse
	r.ModifyPlan(context.Background(), fwresource.ModifyPlanRequest{State: state, Plan: tfsdk.Plan{Schema: config.Schema}}, &resp)
	if len(resp.Diagnostics) != 1 || !strings.Contains(resp.Diagnostics[0].Summary(), "stay as they are") {
		t.Errorf("diagnostics = %v", resp.Diagnostics)
	}
	deleted := fwresource.DeleteResponse{State: state}
	r.Delete(context.Background(), fwresource.DeleteRequest{State: state}, &deleted)
	if deleted.Diagnostics.HasError() || calls() != "" {
		t.Errorf("destroy called n8n: %s %v", calls(), deleted.Diagnostics)
	}
}
