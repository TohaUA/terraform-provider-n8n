package provider

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// lowRequestsPerMinute is where a plan of ordinary size starts to outlast the
// retries of the client.
const lowRequestsPerMinute = 60

type rateLimitSettingsResource struct {
	client *client.Client
}

type rateLimitModel struct {
	ID                         types.String `tfsdk:"id"`
	Enabled                    types.Bool   `tfsdk:"enabled"`
	GlobalReadLimit            types.Int64  `tfsdk:"global_read_limit"`
	GlobalReadWindowSeconds    types.Int64  `tfsdk:"global_read_window_seconds"`
	GlobalWriteLimit           types.Int64  `tfsdk:"global_write_limit"`
	GlobalWriteWindowSeconds   types.Int64  `tfsdk:"global_write_window_seconds"`
	EndpointReadLimit          types.Int64  `tfsdk:"endpoint_read_limit"`
	EndpointReadWindowSeconds  types.Int64  `tfsdk:"endpoint_read_window_seconds"`
	EndpointWriteLimit         types.Int64  `tfsdk:"endpoint_write_limit"`
	EndpointWriteWindowSeconds types.Int64  `tfsdk:"endpoint_write_window_seconds"`
}

func (m *rateLimitModel) fields() []settingField {
	return []settingField{
		{"enabled", "enabled", &m.Enabled},
		{"globalReadLimit", "global_read_limit", &m.GlobalReadLimit},
		{"globalReadWindowSeconds", "global_read_window_seconds", &m.GlobalReadWindowSeconds},
		{"globalWriteLimit", "global_write_limit", &m.GlobalWriteLimit},
		{"globalWriteWindowSeconds", "global_write_window_seconds", &m.GlobalWriteWindowSeconds},
		{"endpointReadLimit", "endpoint_read_limit", &m.EndpointReadLimit},
		{"endpointReadWindowSeconds", "endpoint_read_window_seconds", &m.EndpointReadWindowSeconds},
		{"endpointWriteLimit", "endpoint_write_limit", &m.EndpointWriteLimit},
		{"endpointWriteWindowSeconds", "endpoint_write_window_seconds", &m.EndpointWriteWindowSeconds},
	}
}

func newRateLimitSettingsResource() resource.Resource { return &rateLimitSettingsResource{} }

func (r *rateLimitSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_rate_limit_settings"
}

func (r *rateLimitSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	limit := func(what string) schema.Int64Attribute {
		return schema.Int64Attribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: what + " `0` means no limit.",
			Validators:          []validator.Int64{int64validator.AtLeast(0)},
			PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
		}
	}
	window := func(name string) schema.Int64Attribute {
		return schema.Int64Attribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: "Period that `" + name + "` counts over, in seconds.",
			Validators:          []validator.Int64{int64validator.AtLeast(1)},
			PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Rate limits of n8n's public API, for the whole instance. Use this resource once per instance.\n\n" +
			"Creating it takes over the settings that exist. A setting that is not configured keeps its current value. " +
			"Destroying it leaves all settings as they are. " +
			"The limits count for Terraform too, so a very low one can stop Terraform itself.",
		Attributes: map[string]schema.Attribute{
			"id": settingsIDAttribute(),
			"enabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Whether the limits apply. This needs at least one limit above `0`.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"global_read_limit":             limit("Read requests that one API key may send to all endpoints together."),
			"global_read_window_seconds":    window("global_read_limit"),
			"global_write_limit":            limit("Write requests that one API key may send to all endpoints together."),
			"global_write_window_seconds":   window("global_write_limit"),
			"endpoint_read_limit":           limit("Read requests that one API key may send to one endpoint."),
			"endpoint_read_window_seconds":  window("endpoint_read_limit"),
			"endpoint_write_limit":          limit("Write requests that one API key may send to one endpoint."),
			"endpoint_write_window_seconds": window("endpoint_write_limit"),
		},
	}
}

func (r *rateLimitSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *rateLimitSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		warnSettingsStay(&resp.Diagnostics, "rate limit")
		return
	}
	if r.client == nil || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	var config rateLimitModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetSettings(ctx, client.SettingsRateLimits)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the rate limit settings", err)
		return
	}
	refuseEnvManaged(config, current, &resp.Diagnostics)
	fillFromSettings(config.fields(), current, attr.Value.IsNull)
	checkRateLimits(config, &resp.Diagnostics)
}

func refuseEnvManaged(config rateLimitModel, current client.Settings, diags *diag.Diagnostics) {
	var remote rateLimitModel
	fillFromSettings(remote.fields(), current, anyValue)
	inForce, fixed := remote.fields(), current.EnvManagedFields()
	for i, f := range config.fields() {
		if slices.Contains(fixed, f.field) && isConfigured(f.get()) && !f.get().Equal(inForce[i].get()) {
			diags.AddAttributeError(path.Root(f.attribute), "An environment variable fixes this setting",
				fmt.Sprintf("An environment variable of the n8n server sets %s to %s, and the API cannot change that. "+
					"Leave it out of the configuration, set it to that value, or change the environment variable.", f.attribute, inForce[i].get()))
		}
	}
}

// checkRateLimits looks at the settings as they will be. Values that are not
// known yet are skipped.
func checkRateLimits(m rateLimitModel, diags *diag.Diagnostics) {
	if !m.Enabled.ValueBool() {
		return
	}
	limited := false
	for _, l := range []struct {
		name          string
		limit, window types.Int64
	}{
		{"global_read", m.GlobalReadLimit, m.GlobalReadWindowSeconds},
		{"global_write", m.GlobalWriteLimit, m.GlobalWriteWindowSeconds},
		{"endpoint_read", m.EndpointReadLimit, m.EndpointReadWindowSeconds},
		{"endpoint_write", m.EndpointWriteLimit, m.EndpointWriteWindowSeconds},
	} {
		limit, window := l.limit.ValueInt64(), l.window.ValueInt64()
		limited = limited || l.limit.IsUnknown() || limit > 0
		if limit > 0 && window > 0 && float64(limit)*60/float64(window) < lowRequestsPerMinute {
			diags.AddAttributeWarning(path.Root(l.name+"_limit"), "This rate limit can lock Terraform out",
				fmt.Sprintf("%s_limit allows %d requests in %d seconds, and Terraform's own requests count. "+
					"With less than %d requests per minute, later plans may fail before they can raise the limit again.",
					l.name, limit, window, lowRequestsPerMinute))
		}
	}
	if !limited {
		diags.AddAttributeError(path.Root("enabled"), "Rate limiting needs a limit",
			"enabled is true, but all four limits are 0. Set at least one limit above 0.")
	}
}

func (r *rateLimitSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config rateLimitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || !r.apply(ctx, &plan, config, &resp.Diagnostics) {
		return
	}
	plan.ID = types.StringValue(settingsID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *rateLimitSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	found, err := r.client.GetSettings(ctx, client.SettingsRateLimits)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the rate limit settings", err)
		return
	}
	state := rateLimitModel{ID: types.StringValue(settingsID)}
	fillFromSettings(state.fields(), found, anyValue)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *rateLimitSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config rateLimitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || !r.apply(ctx, &plan, config, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// apply sends the configured values and completes the plan with n8n's answer.
func (r *rateLimitSettingsResource) apply(ctx context.Context, plan *rateLimitModel, config rateLimitModel, diags *diag.Diagnostics) bool {
	settings, err := r.client.GetSettings(ctx, client.SettingsRateLimits)
	if err != nil {
		addAPIError(diags, "reading the rate limit settings", err)
		return false
	}
	overlaySettings(settings, config.fields())
	saved, err := r.client.UpdateSettings(ctx, client.SettingsRateLimits, settings)
	if err != nil {
		addSettingsError(diags, "changing the rate limit settings", err)
		return false
	}
	fillFromSettings(plan.fields(), saved, attr.Value.IsUnknown)
	return true
}

// Delete does nothing, because the settings always exist. ModifyPlan warns.
func (r *rateLimitSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *rateLimitSettingsResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), settingsID)...)
}
