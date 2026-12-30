package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

type aiPreferenceResource struct {
	client *client.Client
}

type aiPreferenceModel struct {
	ID        types.String `tfsdk:"id"`
	Content   types.String `tfsdk:"content"`
	Scope     types.String `tfsdk:"scope"`
	UserID    types.String `tfsdk:"user_id"`
	ProjectID types.String `tfsdk:"project_id"`
}

func newAIPreferenceResource() resource.Resource { return &aiPreferenceResource{} }

func (r *aiPreferenceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ai_preference"
}

// userIDPattern accepts lower case only, because databases may return an ID that way.
var userIDPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (r *aiPreferenceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One instruction that n8n's AI features follow, for one person, one project or the whole instance.\n\n" +
			"A scope holds at most 50 preferences.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"content": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The instruction, up to 2000 characters. Two preferences in the same scope cannot have the same text. " +
					"n8n removes spaces and line breaks at both ends, so they are not allowed: use `trimspace()` around a heredoc.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(trimmedPattern,
						"must not be empty, and must not start or end with a space or a line break; use trimspace() around a heredoc"),
					lengthAtMost(2000),
				},
			},
			"scope": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`user`, `project` or `instance`. Changing it moves the preference.",
				Validators:          []validator.String{stringvalidator.OneOf(scopeUser, scopeProject, scopeInstance)},
			},
			"user_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "User that a preference with the scope `user` belongs to. Defaults to the owner of the API key " +
					"for a new preference, and to the current user for an existing one. " +
					"Required to move a preference to the scope `user`.",
				Validators: []validator.String{stringvalidator.RegexMatches(userIDPattern, "must be the ID of a user, in lower case")},
			},
			"project_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Project that the preference belongs to. Required for the scope `project`. " +
					"`project_id` of another resource, such as `n8n_workflow`, gives the ID. " +
					"Changing it moves the preference.",
				Validators: projectIDValidators(),
			},
		},
	}
}

func (r *aiPreferenceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *aiPreferenceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg aiPreferenceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	checkProjectScope(cfg.Scope, cfg.ProjectID, &resp.Diagnostics)
	known := !cfg.Scope.IsNull() && !cfg.Scope.IsUnknown() && !cfg.UserID.IsUnknown()
	if known && cfg.Scope.ValueString() != scopeUser && !cfg.UserID.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("user_id"), "Unexpected user",
			fmt.Sprintf("user_id belongs to the scope \"user\", but scope is %q.", cfg.Scope.ValueString()))
	}
}

// ModifyPlan fills in user_id where the configuration leaves it out.
func (r *aiPreferenceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var scope, configured types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("scope"), &scope)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("user_id"), &configured)...)
	if resp.Diagnostics.HasError() || !configured.IsNull() {
		return
	}
	userID := types.StringUnknown()
	switch {
	case scope.IsUnknown():
	case scope.ValueString() != scopeUser:
		userID = types.StringNull()
	case !req.State.Raw.IsNull():
		var state aiPreferenceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if state.UserID.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("user_id"), "Missing user",
				fmt.Sprintf("In n8n the preference has the scope %q. Set user_id to move it to a user, "+
					"because n8n does not choose one for an existing preference.", state.Scope.ValueString()))
			return
		}
		userID = state.UserID
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("user_id"), userID)...)
}

func modelOf(p *client.AIPreference) aiPreferenceModel {
	return aiPreferenceModel{
		ID:        types.StringValue(p.ID),
		Content:   types.StringValue(p.Content),
		Scope:     types.StringValue(p.Scope),
		UserID:    types.StringPointerValue(p.UserID),
		ProjectID: types.StringPointerValue(p.ProjectID),
	}
}

func (m aiPreferenceModel) toClient() client.AIPreference {
	return client.AIPreference{
		Content:   m.Content.ValueString(),
		Scope:     m.Scope.ValueString(),
		UserID:    m.UserID.ValueStringPointer(),
		ProjectID: m.ProjectID.ValueStringPointer(),
	}
}

func (r *aiPreferenceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan aiPreferenceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := plan.toClient()
	if plan.UserID.IsUnknown() {
		in.UserID = nil
	}
	created, err := r.client.CreateAIPreference(ctx, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the AI preference", err)
		return
	}
	plan.ID = types.StringValue(created.ID)
	plan.UserID = types.StringPointerValue(created.UserID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *aiPreferenceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state aiPreferenceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.client.GetAIPreference(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the AI preference", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, modelOf(found))...)
}

func (r *aiPreferenceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state aiPreferenceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// n8n has no version check for preferences, so this leaves only the moment
	// between both calls in which a change can be lost.
	current, err := r.client.GetAIPreference(ctx, plan.ID.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the AI preference", err)
		return
	}
	if found := modelOf(current); found != state && found != plan {
		resp.Diagnostics.AddError("The AI preference was changed in n8n",
			"Somebody changed the preference after Terraform read it, so nothing was overwritten. Plan again to see the change.")
		return
	}
	if err := r.client.UpdateAIPreference(ctx, plan.ID.ValueString(), plan.toClient()); err != nil {
		addAPIError(&resp.Diagnostics, "updating the AI preference", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *aiPreferenceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteAIPreference(ctx, id.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the AI preference", err)
	}
}

func (r *aiPreferenceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
