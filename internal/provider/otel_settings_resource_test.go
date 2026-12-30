package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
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
	otel = "n8n_otel_settings.o"
	// What n8n shows instead of a header value.
	headerMask = "__n8n_BLANK_VALUE_e5362baf-c777-4d57-a609-6eaf1f9e87f6"
)

// The endpoint is always local, so that no test can send a trace anywhere.
func otelConfig(body string) string {
	return "resource \"n8n_otel_settings\" \"o\" {\n  exporter_endpoint = \"http://127.0.0.1:9\"\n" + body + "\n}\n"
}

func headersConfig(headers string, version int) string {
	return fmt.Sprintf("exporter_headers_wo = %q\nexporter_headers_wo_version = %d\n", headers, version)
}

func otelValue(attribute string, want knownvalue.Check) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(otel, tfjsonpath.New(attribute), want)
}

func headerNames(names ...string) statecheck.StateCheck {
	return otelValue("exporter_header_names", nameSet(names...))
}

func nameSet(names ...string) knownvalue.Check {
	want := []knownvalue.Check{}
	for _, n := range names {
		want = append(want, knownvalue.StringExact(n))
	}
	return knownvalue.SetExact(want)
}

func remoteHeaders(t *testing.T, want string) resource.TestCheckFunc {
	return remoteSetting(t, client.SettingsOtel, "exporterHeaders", want)
}

func TestAccOtelSettings_basic(t *testing.T) {
	first := otelConfig("enabled = true\nexporter_service_name = \"tfacc\"\ntraces_sample_rate = 0.1\nstartup_connectivity_timeout_ms = 100\nemit_node_start_span = true")
	second := otelConfig("enabled = false\nexporter_protocol = \"grpc\"\nexporter_tracing_path = \"\"\nexporter_service_name = \" padded \"\ntraces_sample_rate = 1\n" +
		"include_node_spans = false\nemit_workflow_start_span = true\nemit_node_start_span = false\ninject_outbound = false\nproduction_executions_only = false")
	settingsTest(t, client.SettingsOtel,
		resource.TestStep{
			PreConfig: changeSettings(t, client.SettingsOtel, "exporterTracingPath", "/kept"),
			Config:    first,
			ConfigStateChecks: []statecheck.StateCheck{
				otelValue("id", knownvalue.StringExact("settings")),
				otelValue("enabled", knownvalue.Bool(true)),
				otelValue("traces_sample_rate", knownvalue.Float64Exact(0.1)),
				// Not configured, so it keeps what n8n had.
				otelValue("exporter_tracing_path", knownvalue.StringExact("/kept")),
				headerNames(),
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				remoteSetting(t, client.SettingsOtel, "tracesSampleRate", "0.1"),
				remoteSetting(t, client.SettingsOtel, "startupConnectivityTimeoutMs", "100"),
				remoteSetting(t, client.SettingsOtel, "exporterTracingPath", "/kept"),
			),
		},
		resource.TestStep{Config: first, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: second,
			Check: resource.ComposeAggregateTestCheckFunc(
				remoteSetting(t, client.SettingsOtel, "enabled", "false"),
				remoteSetting(t, client.SettingsOtel, "exporterProtocol", "grpc"),
				remoteSetting(t, client.SettingsOtel, "exporterTracingPath", ""),
				remoteSetting(t, client.SettingsOtel, "includeNodeSpans", "false"),
				remoteSetting(t, client.SettingsOtel, "emitWorkflowStartSpan", "true"),
				remoteSetting(t, client.SettingsOtel, "emitNodeStartSpan", "false"),
				remoteSetting(t, client.SettingsOtel, "injectOutbound", "false"),
				remoteSetting(t, client.SettingsOtel, "productionExecutionsOnly", "false"),
				remoteSetting(t, client.SettingsOtel, "startupConnectivityTimeoutMs", "100"),
			),
		},
		resource.TestStep{Config: second, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: otel, ImportState: true, ImportStateId: "anything", ImportStateVerify: true},
		resource.TestStep{
			Config: `resource "n8n_tag" "t" { name = "` + randName() + `" }`,
			Check:  remoteSetting(t, client.SettingsOtel, "exporterProtocol", "grpc"),
		},
	)
}

// recordingHeaders returns the header texts of all updates so far.
func recordingHeaders(t *testing.T) (string, func() []string) {
	t.Helper()
	provider, bodies := recordingProxy(t, http.MethodPut)
	return provider, func() []string {
		var sent []string
		for _, body := range bodies() {
			text, _ := body[exporterHeaders].(string)
			sent = append(sent, text)
		}
		return sent
	}
}

func TestAccOtelSettings_headersKeptWithoutVersionChange(t *testing.T) {
	provider, sent := recordingHeaders(t)
	lastSent := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := sent(); len(got) == 0 || got[len(got)-1] != want {
				return fmt.Errorf("sent %q, want %q last", got, want)
			}
			return nil
		}
	}
	settingsTest(t, client.SettingsOtel,
		resource.TestStep{
			Config: provider + otelConfig(headersConfig("x-one=first, x-two = second", 1)),
			Check:  resource.ComposeAggregateTestCheckFunc(lastSent("x-one=first,x-two=second"), remoteHeaders(t, "x-one="+headerMask+",x-two="+headerMask)),
		},
		// A changed value alone is invisible to Terraform by design.
		resource.TestStep{Config: provider + otelConfig(headersConfig("x-one=changed,x-two=second", 1)), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: provider + otelConfig(headersConfig("x-one=changed,x-two=second", 1)+"exporter_tracing_path = \"/b\""),
			Check:  resource.ComposeAggregateTestCheckFunc(lastSent("x-one="+headerMask+",x-two="+headerMask), remoteHeaders(t, "x-one="+headerMask+",x-two="+headerMask)),
		},
		resource.TestStep{
			Config: provider + otelConfig(headersConfig("x-one=changed,x-two=second", 2)+"exporter_tracing_path = \"/b\""),
			Check:  lastSent("x-one=changed,x-two=second"),
		},
		// Without the attribute the headers stay.
		resource.TestStep{
			Config:            provider + otelConfig("exporter_tracing_path = \"/c\""),
			ConfigStateChecks: []statecheck.StateCheck{headerNames("x-one", "x-two")},
			Check:             lastSent("x-one=" + headerMask + ",x-two=" + headerMask),
		},
		// An empty text removes them.
		resource.TestStep{
			Config:            provider + otelConfig("exporter_tracing_path = \"/c\"\nexporter_headers_wo = \"\""),
			ConfigStateChecks: []statecheck.StateCheck{headerNames()},
			Check:             remoteHeaders(t, ""),
		},
		resource.TestStep{Config: provider + otelConfig("exporter_tracing_path = \"/c\"\nexporter_headers_wo = \"\""), ConfigPlanChecks: emptyPlan()},
	)
}

// The version stays the same while the text is not known during the plan.
func TestAccOtelSettings_headerUnknownDuringPlan(t *testing.T) {
	config := func(n int, extra string) string {
		return fmt.Sprintf(`
resource "terraform_data" "new%[1]d" {
  input = "v"
}
resource "n8n_otel_settings" "o" {
  exporter_headers_wo         = "x-one=1,x-new%[1]d=${terraform_data.new%[1]d.output}"
  exporter_headers_wo_version = 1
  %[2]s
}
`, n, extra)
	}
	has := func(names string) resource.TestCheckFunc { return remoteHeaders(t, names) }
	settingsTest(t, client.SettingsOtel,
		resource.TestStep{Config: otelConfig(headersConfig("x-one=1", 1))},
		resource.TestStep{Config: config(1, ""), Check: has("x-one=" + headerMask + ",x-new1=" + headerMask)},
		resource.TestStep{Config: config(2, `exporter_endpoint = "http://127.0.0.1:11"`), Check: has("x-one=" + headerMask + ",x-new2=" + headerMask)},
		resource.TestStep{Config: config(2, `exporter_endpoint = "http://127.0.0.1:11"`), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccOtelSettings_headersNotInState(t *testing.T) {
	settingsTest(t, client.SettingsOtel, resource.TestStep{
		Config: otelConfig(headersConfig("x-one=hush-hush", 1)),
		ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectKnownValue(otel, tfjsonpath.New("exporter_headers_wo"), knownvalue.Null()),
			plancheck.ExpectKnownValue(otel, tfjsonpath.New("exporter_header_names"), nameSet("x-one")),
		}},
		ConfigStateChecks: []statecheck.StateCheck{otelValue("exporter_headers_wo", knownvalue.Null()), headerNames("x-one")},
		Check: func(s *terraform.State) error {
			for k, v := range s.RootModule().Resources[otel].Primary.Attributes {
				if strings.Contains(v, "hush-hush") {
					return fmt.Errorf("the secret is in state under %q", k)
				}
			}
			return nil
		},
	})
}

func TestAccOtelSettings_headerNamesDrift(t *testing.T) {
	provider, sent := recordingHeaders(t)
	cfg := provider + otelConfig(headersConfig("x-one=first,x-two=second", 1))
	edit := func(headers string) func() { return changeSettings(t, client.SettingsOtel, "exporterHeaders", headers) }
	settingsTest(t, client.SettingsOtel,
		resource.TestStep{Config: cfg},
		resource.TestStep{PreConfig: edit("x-one=" + headerMask), Config: cfg, PlanOnly: true, ExpectNonEmptyPlan: true},
		resource.TestStep{
			PreConfig: edit("x-one=" + headerMask + ",x-three=theirs"),
			Config:    cfg,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectKnownValue(otel, tfjsonpath.New("exporter_header_names"), nameSet("x-one", "x-two")),
			}},
			ConfigStateChecks: []statecheck.StateCheck{headerNames("x-one", "x-two")},
			Check: func(*terraform.State) error {
				// Only the header that was missing needs its value.
				if got := sent(); got[len(got)-1] != "x-one="+headerMask+",x-two=second" {
					return fmt.Errorf("sent %q", got)
				}
				return nil
			},
		},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
		// Not configured means not managed.
		resource.TestStep{Config: provider + otelConfig("")},
		resource.TestStep{
			PreConfig:        edit("x-four=theirs"),
			Config:           provider + otelConfig(""),
			ConfigPlanChecks: emptyPlan(),
			Check:            remoteHeaders(t, "x-four="+headerMask),
		},
	)
}

func TestAccOtelSettings_importKeepsHeaders(t *testing.T) {
	settingsTest(t, client.SettingsOtel,
		resource.TestStep{
			PreConfig: changeSettings(t, client.SettingsOtel, "exporterHeaders", "x-one=theirs"),
			Config:    "import {\n  to = n8n_otel_settings.o\n  id = \"settings\"\n}\n" + otelConfig("exporter_tracing_path = \"/imported\""),
			Check:     remoteHeaders(t, "x-one="+headerMask),
		},
		resource.TestStep{Config: otelConfig("exporter_tracing_path = \"/imported\""), ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccOtelSettings_changedOutside(t *testing.T) {
	cfg := otelConfig("traces_sample_rate = 0.5")
	settingsTest(t, client.SettingsOtel,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			PreConfig: changeSettings(t, client.SettingsOtel, "tracesSampleRate", 0.25),
			Config:    cfg,
			Check:     remoteSetting(t, client.SettingsOtel, "tracesSampleRate", "0.5"),
		},
		resource.TestStep{
			PreConfig:        changeSettings(t, client.SettingsOtel, "exporterServiceName", "theirs"),
			Config:           cfg,
			ConfigPlanChecks: emptyPlan(),
			Check:            remoteSetting(t, client.SettingsOtel, "exporterServiceName", "theirs"),
		},
	)
}

func TestAccOtelSettings_invalid(t *testing.T) {
	step := func(body, want string) resource.TestStep {
		return resource.TestStep{Config: "resource \"n8n_otel_settings\" \"o\" {\n" + body + "\n}\n", PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	settingsTest(t, client.SettingsOtel,
		step(`exporter_headers_wo = "authorization"`, `header\s+1`),
		step(`exporter_headers_wo_version = 1`, `exporter_headers_wo`),
		step(`exporter_endpoint = "localhost:4318"`, `http://`),
		step(`exporter_endpoint = "http://"`, `http://`),
		step(`exporter_endpoint = "http://localhost:4318 "`, `must\s+not\s+start\s+or\s+end`),
		step(`exporter_endpoint = ""`, `http://`),
		step(`traces_sample_rate = 1.5`, `between`),
		step(`exporter_protocol = "http/json"`, `grpc`),
		step(`exporter_service_name = ""`, `at\s+least\s+1`),
		step(`startup_connectivity_timeout_ms = -1`, `at\s+least\s+0`),
	)
}

func TestParseHeaders(t *testing.T) {
	got, err := parseHeaders("\n authorization = Bearer a=b , x-empty=,,x-two=2\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []header{{"authorization", "Bearer a=b"}, {"x-empty", ""}, {"x-two", "2"}}; !slices.Equal(got, want) {
		t.Errorf("headers = %v, want %v", got, want)
	}
	if got, err := parseHeaders(" "); err != nil || len(got) != 0 {
		t.Errorf("blank text = %v, %v", got, err)
	}
}

func TestParseHeaders_errorsHideTheText(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"comma in the value":       {"x-one=1,hush-hush", "header 2"},
		"no name":                  {"=hush-hush", "header 1"},
		"colon instead of equals":  {"authorization: Bearer hush-hush==", "header 1"},
		"line break in the value":  {"x-one=1\nx-two=hush-hush", "header 1"},
		"same name twice":          {"hush-hush=1,hush-hush=2", "header 2"},
		"the placeholder from n8n": {"x-one=hush-hush,x-two=" + headerMask, "header 2"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseHeaders(tc.text)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q in it", err, tc.want)
			}
			if strings.Contains(err.Error(), "hush-hush") {
				t.Errorf("the text is in the error: %v", err)
			}
		})
	}
}

func TestMergeHeaders(t *testing.T) {
	configured := []header{{"a", "1"}, {"b", "2"}}
	for name, tc := range map[string]struct {
		current string
		dropped []string
		sendAll bool
		want    string
	}{
		"all there":                   {"a=M,b=M", nil, false, "a=M,b=M"},
		"one missing":                 {"a=M", nil, false, "a=M,b=2"},
		"one was emptied":             {"a=M,b=", nil, false, "a=M,b=2"},
		"the plan removes c":          {"a=M,b=M,c=M", []string{"c"}, false, "a=M,b=M"},
		"c appeared after the plan":   {"a=M,b=M,c=M", nil, false, "a=M,b=M,c=M"},
		"new version":                 {"a=M,b=M", nil, true, "a=1,b=2"},
		"new version, c is unplanned": {"a=M,c=M", nil, true, "a=1,b=2,c=M"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := mergeHeaders(configured, tc.current, tc.dropped, tc.sendAll); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

const defaultOtel = `{"enabled":false,"exporterProtocol":"http/protobuf","exporterEndpoint":"http://127.0.0.1:9","exporterTracingPath":"/v1/traces",` +
	`"exporterServiceName":"n8n","exporterHeaders":"x-one=` + headerMask + `","tracesSampleRate":1,"startupConnectivityTimeoutMs":2000,"includeNodeSpans":true,` +
	`"emitWorkflowStartSpan":false,"emitNodeStartSpan":false,"injectOutbound":true,"productionExecutionsOnly":true}`

func otelModelWith(names types.Set, edit func(*otelModel)) otelModel {
	m := otelModel{ExporterHeaderNames: names}
	if edit != nil {
		edit(&m)
	}
	return m
}

func TestOtelSettings_envManaged(t *testing.T) {
	c := envManagedServer(t, defaultOtel, "The following field(s) are managed by environment variables and cannot be changed through the API: exporterEndpoint")
	r := &otelSettingsResource{client: c}
	config := configOnly(t, r, otelModelWith(types.SetNull(types.StringType), func(m *otelModel) {
		m.ExporterEndpoint = types.StringValue("http://127.0.0.1:10")
		m.ExporterHeadersWO = types.StringValue("x-one=hush-hush")
	}))
	resp := fwresource.CreateResponse{State: tfsdk.State{Schema: config.Schema}}
	r.Create(context.Background(), fwresource.CreateRequest{Config: config, Plan: tfsdk.Plan(config)}, &resp)
	if len(resp.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %v, want one", resp.Diagnostics)
	}
	detail := resp.Diagnostics[0].Detail()
	if !strings.Contains(detail, "exporterEndpoint") || !strings.Contains(detail, "Keep the values that n8n has now") || strings.Contains(detail, "hush-hush") {
		t.Errorf("detail = %s", detail)
	}
}

// Terraform prints the source line of the attribute that a diagnostic points to.
func showsSourceLine(diags diag.Diagnostics, attribute string) bool {
	for _, d := range diags {
		if at, ok := d.(diag.DiagnosticWithPath); ok && at.Path().Equal(path.Root(attribute)) {
			return true
		}
	}
	return false
}

func TestHeadersValidator_hidesTheSourceLine(t *testing.T) {
	var resp validator.StringResponse
	headersValidator{}.ValidateString(context.Background(), validator.StringRequest{
		Path: path.Root("exporter_headers_wo"), ConfigValue: types.StringValue("x-one=hush-hush,broken"),
	}, &resp)
	if !resp.Diagnostics.HasError() || showsSourceLine(resp.Diagnostics, "exporter_headers_wo") {
		t.Errorf("diagnostics = %v, want an error without a source line", resp.Diagnostics)
	}
	if d := resp.Diagnostics[0]; !strings.Contains(d.Summary()+d.Detail(), "exporter_headers_wo") {
		t.Errorf("the error does not name the attribute: %v", d)
	}
}

func TestOtelSettings_warnings(t *testing.T) {
	ctx := context.Background()
	c, _ := fakeServer(t, map[string]string{"GET /settings/otel": defaultOtel})
	r := &otelSettingsResource{client: c}
	names := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("x-one")})
	withHeaders := func(version types.Int64) func(*otelModel) {
		return func(m *otelModel) {
			m.ExporterHeadersWO = types.StringValue("x-one=hush-hush")
			m.ExporterHeadersWOVersion = version
		}
	}
	null, state := types.SetNull(types.StringType), configOnly(t, r, otelModelWith(names, nil))
	for name, tc := range map[string]struct {
		config tfsdk.Config
		state  tfsdk.State
		want   string
	}{
		"create replaces headers": {configOnly(t, r, otelModelWith(null, withHeaders(types.Int64Value(1)))), tfsdk.State{Schema: state.Schema}, "x-one"},
		"create keeps headers":    {configOnly(t, r, otelModelWith(null, nil)), tfsdk.State{Schema: state.Schema}, ""},
		"version after an import": {configOnly(t, r, otelModelWith(null, withHeaders(types.Int64Value(1)))), tfsdk.State(state), "x-one"},
		"no version after import": {configOnly(t, r, otelModelWith(null, withHeaders(types.Int64Null()))), tfsdk.State(state), ""},
	} {
		t.Run(name, func(t *testing.T) {
			var m otelModel
			if diags := tc.config.Get(ctx, &m); diags.HasError() {
				t.Fatal(diags)
			}
			m.ExporterHeadersWO = types.StringNull()
			plan := tfsdk.Plan(configOnly(t, r, m))
			resp := fwresource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(ctx, fwresource.ModifyPlanRequest{Config: tc.config, Plan: plan, State: tc.state}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			if tc.want == "" {
				if len(resp.Diagnostics) != 0 {
					t.Errorf("unexpected: %v", resp.Diagnostics)
				}
				return
			}
			if showsSourceLine(resp.Diagnostics, "exporter_headers_wo") {
				t.Error("Terraform would print the line with the headers")
			}
			if len(resp.Diagnostics) != 1 || !strings.Contains(resp.Diagnostics[0].Detail(), tc.want) || strings.Contains(resp.Diagnostics[0].Detail(), "hush-hush") {
				t.Errorf("diagnostics = %v, want one with %q", resp.Diagnostics, tc.want)
			}
		})
	}

	var destroyed fwresource.ModifyPlanResponse
	r.ModifyPlan(ctx, fwresource.ModifyPlanRequest{State: tfsdk.State(state), Plan: tfsdk.Plan{Schema: state.Schema}}, &destroyed)
	if len(destroyed.Diagnostics) != 1 || !strings.Contains(destroyed.Diagnostics[0].Summary(), "stay as they are") {
		t.Errorf("destroy: %v", destroyed.Diagnostics)
	}
}

// What appears between plan and apply is not in the plan, so it has to survive.
func TestOtelSettings_updateKeepsHeaderAddedAfterPlan(t *testing.T) {
	remote := strings.Replace(defaultOtel, "x-one="+headerMask, "x-one="+headerMask+",x-new="+headerMask, 1)
	c, calls := fakeServer(t, map[string]string{"GET /settings/otel": remote, "PUT /settings/otel": remote})
	r := &otelSettingsResource{client: c}
	names := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("x-one")})
	at := func(version int64) otelModel {
		return otelModelWith(names, func(m *otelModel) { m.ExporterHeadersWOVersion = types.Int64Value(version) })
	}
	config := at(2)
	config.ExporterHeadersWO = types.StringValue("x-one=second")
	resp := fwresource.UpdateResponse{State: tfsdk.State(configOnly(t, r, at(1)))}
	r.Update(context.Background(), fwresource.UpdateRequest{
		Config: configOnly(t, r, config), Plan: tfsdk.Plan(configOnly(t, r, at(2))), State: tfsdk.State(configOnly(t, r, at(1))),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if want := `"exporterHeaders":"x-one=second,x-new=` + headerMask + `"`; !strings.Contains(calls(), want) {
		t.Errorf("the update sent:\n%s", calls())
	}
}
