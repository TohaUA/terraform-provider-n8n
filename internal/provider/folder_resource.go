package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

type folderResource struct {
	client *client.Client
}

type folderModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	ProjectID      types.String `tfsdk:"project_id"`
	ParentFolderID types.String `tfsdk:"parent_folder_id"`
}

func newFolderResource() resource.Resource { return &folderResource{} }

func (r *folderResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_folder"
}

func (r *folderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A folder for workflows.\n\n" +
			"Folders are free, but the instance must be registered for the Community edition: " +
			"in n8n, open **Settings > Usage and plan** and request the free activation key.\n\n" +
			"n8n archives the workflows in a folder when the folder is deleted. " +
			"To prevent that, this resource refuses to delete a folder that is not empty.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Folder name.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 128)},
			},
			"project_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Project that holds the folder. Defaults to the personal project of the API key's owner. " +
					"n8n cannot move a folder to another project, so this cannot be changed.",
				Validators:    projectIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"parent_folder_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Folder that holds this one. When omitted, the folder is at the top level of its project.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (r *folderResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *folderResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("project_id"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("project_id"), &after)...)
	if resp.Diagnostics.HasError() || after.IsUnknown() || after.Equal(before) {
		return
	}
	resp.Diagnostics.AddAttributeError(path.Root("project_id"), "The folder's project cannot be changed",
		fmt.Sprintf("n8n cannot move a folder from project %s to %s. Create a folder in the other project, "+
			"move the workflows to it, and then remove this one.", before.ValueString(), after.ValueString()))
}

func (r *folderResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan folderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	projectID := client.PersonalProject
	if !plan.ProjectID.IsUnknown() && !plan.ProjectID.IsNull() {
		projectID = plan.ProjectID.ValueString()
	}
	f, err := r.client.CreateFolder(ctx, projectID, plan.Name.ValueString(), plan.ParentFolderID.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the folder", err)
		return
	}
	// The alias still finds the folder if resolving the real ID fails below.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), f.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	if plan.ProjectID.IsUnknown() {
		if projectID, err = r.client.FolderProjectID(ctx, projectID, f); err != nil {
			addAPIError(&resp.Diagnostics, "reading the new folder", err)
			return
		}
	}
	plan.ID = types.StringValue(f.ID)
	plan.ProjectID = types.StringValue(projectID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *folderResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state folderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	f, err := r.client.GetFolder(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the folder", err)
		return
	}
	// The alias gets here through an import, or a create that failed halfway.
	if state.ProjectID.ValueString() == client.PersonalProject {
		projectID, err := r.client.FolderProjectID(ctx, client.PersonalProject, f)
		if err != nil {
			addAPIError(&resp.Diagnostics, "reading the folder's project", err)
			return
		}
		state.ProjectID = types.StringValue(projectID)
	}
	state.Name = types.StringValue(f.Name)
	state.ParentFolderID = stringOrNull(f.ParentFolderID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *folderResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan folderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.UpdateFolder(ctx, plan.ProjectID.ValueString(), plan.ID.ValueString(), plan.Name.ValueString(), plan.ParentFolderID.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "updating the folder", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *folderResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state folderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	f, err := r.client.GetFolder(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "checking whether the folder is empty", err)
		return
	}
	if f.TotalWorkflows > 0 || f.TotalSubFolders > 0 {
		resp.Diagnostics.AddError("The folder is not empty",
			fmt.Sprintf("Folder %q holds %d workflow(s) and %d sub-folder(s). Deleting it would archive the workflows "+
				"and delete the sub-folders. Move or delete them first.", f.Name, f.TotalWorkflows, f.TotalSubFolders))
		return
	}
	err = r.client.DeleteFolder(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the folder", err)
	}
}

func (r *folderResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, id, ok := strings.Cut(req.ID, "/")
	if !ok || projectID == "" || id == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Use project_id/folder_id, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
