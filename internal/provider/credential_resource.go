package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
	"github.com/tohaua/terraform-provider-n8n/internal/jsonsubset"
)

type credentialResource struct {
	client *client.Client
}

type credentialModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Type          types.String `tfsdk:"type"`
	Description   types.String `tfsdk:"description"`
	DataWO        types.String `tfsdk:"data_wo"`
	DataWOVersion types.Int64  `tfsdk:"data_wo_version"`
	ProjectID     types.String `tfsdk:"project_id"`
}

func newCredentialResource() resource.Resource { return &credentialResource{} }

func (r *credentialResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_credential"
}

func (r *credentialResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A credential for use in workflows. The secret data is write-only: it never reaches the plan or the state.\n\n" +
			"n8n does not return secret data, so changes made to it outside Terraform cannot be detected. " +
			"OAuth credentials can be created, but somebody still has to approve the access once in the n8n UI.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Credential name.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 128)},
			},
			"type": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Credential type, such as `httpBasicAuth`. Changing it also sends `data_wo`, whatever its version.",
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Description, up to 512 characters.",
				Validators:          []validator.String{notBlank(), stringvalidator.UTF8LengthAtMost(512)},
			},
			"data_wo": schema.StringAttribute{
				Required:  true,
				WriteOnly: true,
				Sensitive: true,
				MarkdownDescription: "Secret data as a JSON object, with the fields that the type defines. " +
					"Sent when the credential is created and whenever `data_wo_version` changes.",
				Validators: []validator.String{jsonObjectValidator{}},
			},
			"data_wo_version": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "Change this number to send `data_wo` again, for example after rotating a secret. " +
					"This replaces all stored data, so an OAuth credential has to be approved again. " +
					"That includes setting it for the first time on an imported credential.",
			},
			"project_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Project that owns the credential. Defaults to the personal project of the API key's owner. " +
					"Changing it moves the credential. n8n reveals the project only to API keys of the instance owner " +
					"and admins; with other keys this stays empty unless set.",
				Validators:    projectIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *credentialResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *credentialResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("data_wo_version"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("data_wo_version"), &after)...)
	if !resp.Diagnostics.HasError() && resendsAfterImport(before, after) {
		resp.Diagnostics.AddAttributeWarning(path.Root("data_wo_version"), "All stored credential data will be replaced",
			"Setting data_wo_version for the first time sends data_wo and replaces everything stored in n8n, "+
				"including the tokens of an OAuth credential. Leave it out to keep the stored data.")
	}
}

// resendsAfterImport spots the change that looks harmless in a plan: a version
// number that appears where there was none.
func resendsAfterImport(before, after types.Int64) bool {
	return before.IsNull() && !after.IsNull()
}

func (r *credentialResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan credentialModel
	var secret types.String
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("data_wo"), &secret)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data, err := decodeObject(secret.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("data_wo"), "Invalid credential data", err.Error())
		return
	}
	created, err := r.client.CreateCredential(ctx, client.CredentialCreate{
		Name:        plan.Name.ValueString(),
		Type:        plan.Type.ValueString(),
		Description: plan.Description.ValueString(),
		Data:        data,
		ProjectID:   plan.ProjectID.ValueString(),
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the credential", err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), created.ID)...)
	if plan.ProjectID.IsUnknown() {
		plan.ProjectID, err = r.projectID(ctx, created.ID, types.StringNull())
		if err != nil {
			addAPIError(&resp.Diagnostics, "reading the new credential", err)
			return
		}
	}
	plan.ID = types.StringValue(created.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *credentialResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state credentialModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.client.GetCredential(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the credential", err)
		return
	}
	state.ProjectID, err = r.projectID(ctx, found.ID, state.ProjectID)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the credential's project", err)
		return
	}
	state.Name = types.StringValue(found.Name)
	state.Type = types.StringValue(found.Type)
	if state.Description.IsNull() || !sameTrimmed(state.Description.ValueString(), found.Description) {
		state.Description = stringOrNull(found.Description)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *credentialResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state credentialModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	in := client.CredentialUpdate{Name: plan.Name.ValueString(), Description: plan.Description.ValueString()}
	typeChanged := !plan.Type.Equal(state.Type)
	if typeChanged {
		in.Type = plan.Type.ValueString()
	}
	if typeChanged || !plan.DataWOVersion.Equal(state.DataWOVersion) {
		var secret types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("data_wo"), &secret)...)
		if resp.Diagnostics.HasError() {
			return
		}
		data, err := decodeObject(secret.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("data_wo"), "Invalid credential data", err.Error())
			return
		}
		in.Data = data
	}
	if err := r.client.UpdateCredential(ctx, id, in); err != nil {
		addAPIError(&resp.Diagnostics, "updating the credential", err)
		return
	}
	if plan.ProjectID.IsUnknown() {
		plan.ProjectID = state.ProjectID
	}
	if !plan.ProjectID.Equal(state.ProjectID) {
		if err := r.client.TransferCredential(ctx, id, plan.ProjectID.ValueString()); err != nil {
			addAPIError(&resp.Diagnostics, "moving the credential to another project", err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *credentialResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteCredential(ctx, id.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the credential", err)
	}
}

func (r *credentialResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// projectID returns known when the API key may not list credentials, which is
// the only way to learn the project.
func (r *credentialResource) projectID(ctx context.Context, id string, known types.String) (types.String, error) {
	found, err := r.client.CredentialProjectID(ctx, id)
	if client.IsForbidden(err) {
		return known, nil
	}
	if err != nil {
		return known, err
	}
	return types.StringValue(found), nil
}

// decodeObject keeps the input out of its errors, because it holds secrets.
func decodeObject(s string) (map[string]any, error) {
	v, err := jsonsubset.Decode(s)
	if err != nil {
		return nil, errors.New("the value must be a JSON object, but it is not valid JSON")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("the value must be a JSON object")
	}
	return m, nil
}

type jsonObjectValidator struct{}

func (jsonObjectValidator) Description(context.Context) string { return "must be a JSON object" }

func (v jsonObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (jsonObjectValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := decodeObject(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON", err.Error())
	}
}
