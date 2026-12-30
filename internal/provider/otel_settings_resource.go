package provider

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const exporterHeaders = "exporterHeaders"

var endpointPattern = regexp.MustCompile(`(?i)^\s*https?://[^\s/?#]`)

type otelSettingsResource struct {
	client *client.Client
}

type otelModel struct {
	ID                           types.String  `tfsdk:"id"`
	Enabled                      types.Bool    `tfsdk:"enabled"`
	ExporterProtocol             types.String  `tfsdk:"exporter_protocol"`
	ExporterEndpoint             types.String  `tfsdk:"exporter_endpoint"`
	ExporterTracingPath          types.String  `tfsdk:"exporter_tracing_path"`
	ExporterServiceName          types.String  `tfsdk:"exporter_service_name"`
	ExporterHeadersWO            types.String  `tfsdk:"exporter_headers_wo"`
	ExporterHeadersWOVersion     types.Int64   `tfsdk:"exporter_headers_wo_version"`
	ExporterHeaderNames          types.Set     `tfsdk:"exporter_header_names"`
	TracesSampleRate             types.Float64 `tfsdk:"traces_sample_rate"`
	StartupConnectivityTimeoutMs types.Int64   `tfsdk:"startup_connectivity_timeout_ms"`
	IncludeNodeSpans             types.Bool    `tfsdk:"include_node_spans"`
	EmitWorkflowStartSpan        types.Bool    `tfsdk:"emit_workflow_start_span"`
	EmitNodeStartSpan            types.Bool    `tfsdk:"emit_node_start_span"`
	InjectOutbound               types.Bool    `tfsdk:"inject_outbound"`
	ProductionExecutionsOnly     types.Bool    `tfsdk:"production_executions_only"`
}

// fields leaves out the headers, which need more care than a plain value.
func (m *otelModel) fields() []settingField {
	return []settingField{
		{"enabled", "enabled", &m.Enabled},
		{"exporterProtocol", "exporter_protocol", &m.ExporterProtocol},
		{"exporterEndpoint", "exporter_endpoint", &m.ExporterEndpoint},
		{"exporterTracingPath", "exporter_tracing_path", &m.ExporterTracingPath},
		{"exporterServiceName", "exporter_service_name", &m.ExporterServiceName},
		{"tracesSampleRate", "traces_sample_rate", &m.TracesSampleRate},
		{"startupConnectivityTimeoutMs", "startup_connectivity_timeout_ms", &m.StartupConnectivityTimeoutMs},
		{"includeNodeSpans", "include_node_spans", &m.IncludeNodeSpans},
		{"emitWorkflowStartSpan", "emit_workflow_start_span", &m.EmitWorkflowStartSpan},
		{"emitNodeStartSpan", "emit_node_start_span", &m.EmitNodeStartSpan},
		{"injectOutbound", "inject_outbound", &m.InjectOutbound},
		{"productionExecutionsOnly", "production_executions_only", &m.ProductionExecutionsOnly},
	}
}

func newOtelSettingsResource() resource.Resource { return &otelSettingsResource{} }

func (r *otelSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_otel_settings"
}

func (r *otelSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	flag := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: description,
			PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
		}
	}
	text := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: description,
			Validators:          validators,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "OpenTelemetry settings of the whole n8n instance. Use this resource once per instance.\n\n" +
			"Creating it takes over the settings that exist. A setting that is not configured keeps its current value. " +
			"Destroying it leaves all settings as they are.",
		Attributes: map[string]schema.Attribute{
			"id":      settingsIDAttribute(),
			"enabled": flag("Whether n8n exports traces."),
			"exporter_protocol": text("`http/protobuf`, usually on port 4318, or `grpc`, usually on port 4317.",
				stringvalidator.OneOf("http/protobuf", "grpc")),
			"exporter_endpoint": text("Base URL of the collector. `https://` turns on TLS, for `grpc` too.",
				stringvalidator.RegexMatches(endpointPattern, "must be a URL that starts with http:// or https://"), trimmed()),
			"exporter_tracing_path": text("Path that is appended to the endpoint. Not used with `grpc`."),
			"exporter_service_name": text("The `service.name` of every span.", stringvalidator.LengthAtLeast(1)),
			"exporter_headers_wo": schema.StringAttribute{
				Optional:  true,
				WriteOnly: true,
				Sensitive: true,
				MarkdownDescription: "Headers for the collector, such as `authorization=Bearer abc,x-tenant=acme`. A value cannot contain a comma: " +
					"n8n reads what follows it as the next header, whose name is not secret. " +
					"The values are write-only: they never reach the plan or the state. The names do, in `exporter_header_names`. " +
					"n8n does not return the values, so a value that is changed outside Terraform cannot be detected. " +
					"All headers are sent when the resource is created and whenever `exporter_headers_wo_version` changes. " +
					"With the same version, only a header that n8n does not have is sent. " +
					"Headers that are not listed here are removed. Set this to `\"\"` to remove all, or leave it out to keep what n8n has.",
				Validators: []validator.String{headersValidator{}},
			},
			"exporter_headers_wo_version": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "Change this number to send all of `exporter_headers_wo` again, for example after rotating a token. " +
					"That includes setting it for the first time on imported settings.",
				Validators: []validator.Int64{int64validator.AlsoRequires(path.MatchRoot("exporter_headers_wo"))},
			},
			"exporter_header_names": schema.SetAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Names of the headers that n8n sends to the collector.",
				PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"traces_sample_rate": schema.Float64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Share of traces to export, from `0` (none) to `1` (all).",
				Validators:          []validator.Float64{float64validator.Between(0, 1)},
				PlanModifiers:       []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},
			},
			"startup_connectivity_timeout_ms": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "How long n8n waits when it checks that the collector is reachable, in milliseconds.",
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"include_node_spans":         flag("Whether every node execution gets a span, besides the one of the workflow."),
			"emit_workflow_start_span":   flag("Whether a span is sent at once when an execution starts."),
			"emit_node_start_span":       flag("Whether a span is sent at once when a node starts. Needs `include_node_spans`."),
			"inject_outbound":            flag("Whether HTTP requests of nodes carry the trace context."),
			"production_executions_only": flag("Whether manual executions are left out."),
		},
	}
}

func (r *otelSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *otelSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		warnSettingsStay(&resp.Diagnostics, "OpenTelemetry")
		return
	}
	var config, plan otelModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || config.ExporterHeadersWO.IsNull() {
		return
	}
	namesPath := path.Root("exporter_header_names")
	var state *otelModel
	if !req.State.Raw.IsNull() {
		state = &otelModel{}
		resp.Diagnostics.Append(req.State.Get(ctx, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if config.ExporterHeadersWO.IsUnknown() {
		if state != nil && !plan.ExporterHeadersWOVersion.Equal(state.ExporterHeadersWOVersion) {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, namesPath, types.SetUnknown(types.StringType))...)
		}
	} else {
		headers, ok := configuredHeaders(config, &resp.Diagnostics)
		if !ok {
			return
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, namesPath, namesOf(headers))...)
	}
	r.warnReplacedHeaders(ctx, state, plan, &resp.Diagnostics)
}

// warnReplacedHeaders covers the two plans that look harmless but overwrite
// values which nobody can read back: taking over existing settings, and a
// version number that appears where there was none.
func (r *otelSettingsResource) warnReplacedHeaders(ctx context.Context, state *otelModel, plan otelModel, diags *diag.Diagnostics) {
	var names []string
	if state != nil {
		if resendsAfterImport(state.ExporterHeadersWOVersion, plan.ExporterHeadersWOVersion) {
			diags.Append(state.ExporterHeaderNames.ElementsAs(ctx, &names, false)...)
		}
	} else if r.client != nil {
		current, err := r.client.GetSettings(ctx, client.SettingsOtel)
		if err != nil {
			addAPIError(diags, "reading the OpenTelemetry settings", err)
			return
		}
		names = namesOf(currentHeaders(current))
	}
	if len(names) > 0 {
		diags.AddAttributeWarning(path.Root("exporter_headers_wo"), "Stored OpenTelemetry headers will be replaced",
			"n8n has these headers: "+strings.Join(names, ", ")+". exporter_headers_wo replaces all of them, and n8n cannot show the old values. "+
				"To keep them, import the settings and leave out exporter_headers_wo_version, or leave out both attributes.")
	}
}

func configuredHeaders(config otelModel, diags *diag.Diagnostics) ([]header, bool) {
	headers, err := parseHeaders(config.ExporterHeadersWO.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("exporter_headers_wo"), "Invalid headers", err.Error())
	}
	return headers, err == nil
}

func currentHeaders(s client.Settings) []header {
	text, _ := s[exporterHeaders].(string)
	return maskedHeaders(text)
}

func (r *otelSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config otelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || !r.apply(ctx, &plan, nil, config, &resp.Diagnostics) {
		return
	}
	plan.ID = types.StringValue(settingsID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *otelSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state otelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.client.GetSettings(ctx, client.SettingsOtel)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the OpenTelemetry settings", err)
		return
	}
	fillFromSettings(state.fields(), found, anyValue)
	resp.Diagnostics.Append(setHeaderNames(ctx, &state, found)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *otelSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config otelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || !r.apply(ctx, &plan, &state, config, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// apply sends the configured values and completes the plan with n8n's answer.
// The state is nil when the resource is created.
func (r *otelSettingsResource) apply(ctx context.Context, plan, state *otelModel, config otelModel, diags *diag.Diagnostics) bool {
	settings, err := r.client.GetSettings(ctx, client.SettingsOtel)
	if err != nil {
		addAPIError(diags, "reading the OpenTelemetry settings", err)
		return false
	}
	overlaySettings(settings, config.fields())
	if isConfigured(config.ExporterHeadersWO) && !overlayHeaders(ctx, settings, plan, state, config, diags) {
		return false
	}
	saved, err := r.client.UpdateSettings(ctx, client.SettingsOtel, settings)
	if err != nil {
		addSettingsError(diags, "changing the OpenTelemetry settings", err)
		return false
	}
	fillFromSettings(plan.fields(), saved, attr.Value.IsUnknown)
	if plan.ExporterHeaderNames.IsUnknown() {
		diags.Append(setHeaderNames(ctx, plan, saved)...)
	}
	return !diags.HasError()
}

func overlayHeaders(ctx context.Context, settings client.Settings, plan, state *otelModel, config otelModel, diags *diag.Diagnostics) bool {
	configured, ok := configuredHeaders(config, diags)
	if !ok {
		return false
	}
	current := namesOf(currentHeaders(settings))
	sendAll, dropped := true, current
	if state != nil {
		sendAll = !plan.ExporterHeadersWOVersion.Equal(state.ExporterHeadersWOVersion)
		var planned []string
		diags.Append(state.ExporterHeaderNames.ElementsAs(ctx, &dropped, false)...)
		if !plan.ExporterHeaderNames.IsUnknown() {
			diags.Append(plan.ExporterHeaderNames.ElementsAs(ctx, &planned, false)...)
		}
		if diags.HasError() {
			return false
		}
		dropped = slices.DeleteFunc(dropped, func(name string) bool { return slices.Contains(planned, name) })
	}
	// The text goes back as it came if it can: an environment variable that
	// fixes the headers makes n8n refuse even another order.
	if !sendAll && sameNames(namesOf(configured), current) {
		return true
	}
	text, _ := settings[exporterHeaders].(string)
	settings[exporterHeaders] = mergeHeaders(configured, text, dropped, sendAll)
	return true
}

func sameNames(a, b []string) bool {
	a, b = slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b))
	return slices.Equal(a, b)
}

func setHeaderNames(ctx context.Context, m *otelModel, s client.Settings) diag.Diagnostics {
	names, diags := types.SetValueFrom(ctx, types.StringType, namesOf(currentHeaders(s)))
	m.ExporterHeaderNames = names
	return diags
}

// Delete does nothing, because the settings always exist. ModifyPlan warns.
func (r *otelSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *otelSettingsResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), settingsID)...)
}
