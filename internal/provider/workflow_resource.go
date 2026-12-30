package provider

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const (
	publishTimeout  = 2 * time.Minute
	publishInterval = time.Second
)

type workflowResource struct {
	client *client.Client
}

type workflowModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Definition  types.String `tfsdk:"definition"`
	Published   types.Bool   `tfsdk:"published"`
	Archived    types.Bool   `tfsdk:"archived"`
	TagIDs      types.Set    `tfsdk:"tag_ids"`
	ProjectID   types.String `tfsdk:"project_id"`
	FolderID    types.String `tfsdk:"folder_id"`
}

func newWorkflowResource() resource.Resource { return &workflowResource{} }

func (r *workflowResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workflow"
}

func (r *workflowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workflow, from a JSON definition such as a file exported from the n8n editor.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Workflow name. A name inside `definition` is ignored.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 128)},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Workflow description.",
				Validators:          []validator.String{notBlank()},
			},
			"definition": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Workflow document as JSON, with `nodes`, `connections` and optionally `settings`, " +
					"`nodeGroups` and `pinData`. Other keys, such as those in an exported file, are ignored. " +
					"Fields that n8n adds by itself are not reported as drift. Neither are `nodeGroups` and `pinData` " +
					"that were added in the editor; they are kept.",
				Validators:    []validator.String{definitionValidator{}},
				PlanModifiers: []planmodifier.String{ignoreFormatting{}},
			},
			"published": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Whether the workflow is live, so that its triggers run. Needs at least one trigger node. " +
					"Changes to a published workflow go live on apply. Defaults to `false`.",
			},
			"archived": schema.BoolAttribute{
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether somebody archived the workflow in n8n. Apply restores an archived workflow.",
			},
			"tag_ids": schema.SetAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "IDs of the workflow's tags. When omitted, tags are left alone; use `[]` to remove them all.",
			},
			"project_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Project that owns the workflow. Defaults to the personal project of the API key's owner. " +
					"Changing it moves the workflow.",
				Validators:    projectIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"folder_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Folder that holds the workflow. When omitted, the workflow is at the top level of its project.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (r *workflowResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *workflowResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("definition"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("definition"), &after)...)
	if resp.Diagnostics.HasError() || after.IsUnknown() {
		return
	}
	old, errOld := normalizeDefinition(before.ValueString())
	updated, errNew := normalizeDefinition(after.ValueString())
	if errOld != nil || errNew != nil {
		return
	}
	removed := removedSettings(old["settings"].(map[string]any), updated["settings"].(map[string]any))
	if len(removed) > 0 {
		resp.Diagnostics.AddAttributeWarning(path.Root("definition"), "Removed workflow settings keep their value",
			fmt.Sprintf("n8n does not reset a setting that is left out, so these keep their current value: %s. "+
				"To change one, give it an explicit value.", strings.Join(removed, ", ")))
	}
	renamed := renamedNodes(old["nodes"].([]any), updated["nodes"].([]any))
	if len(renamed) > 0 {
		resp.Diagnostics.AddAttributeWarning(path.Root("definition"), "Renamed nodes get a new ID",
			fmt.Sprintf("Nodes without an id are recognised by their name, and these names are gone: %s. "+
				"If you renamed a node, n8n treats it as a new one with a new ID, and a webhook may get a new address. "+
				"To prevent that, copy the node's current id and webhookId from n8n into the definition.", strings.Join(renamed, ", ")))
	}
}

func (r *workflowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workflowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, err := normalizeDefinition(plan.Definition.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("definition"), "Invalid workflow definition", err.Error())
		return
	}
	body["name"] = plan.Name.ValueString()
	if !plan.Description.IsNull() {
		body["description"] = plan.Description.ValueString()
	}
	if !plan.ProjectID.IsUnknown() && !plan.ProjectID.IsNull() {
		body["projectId"] = plan.ProjectID.ValueString()
	}
	if !plan.FolderID.IsNull() {
		body["parentFolderId"] = plan.FolderID.ValueString()
	}
	id, err := r.client.CreateWorkflow(ctx, body)
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the workflow", err)
		return
	}
	// Recorded at once, so that a failure below does not orphan the workflow.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)

	plan.ID = types.StringValue(id)
	if !plan.TagIDs.IsNull() && len(plan.TagIDs.Elements()) > 0 {
		if !r.setTags(ctx, plan, &resp.Diagnostics) {
			return
		}
	}
	if plan.Published.ValueBool() && !r.publish(ctx, id, &resp.Diagnostics) {
		return
	}
	w, err := r.client.GetWorkflow(ctx, id)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the new workflow", err)
		return
	}
	plan.ProjectID = types.StringValue(w.ProjectID())
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *workflowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workflowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	w, err := r.client.GetWorkflow(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the workflow", err)
		return
	}
	definition, err := reconcileDefinition(state.Definition.ValueString(), remoteDefinition(w))
	if err != nil {
		resp.Diagnostics.AddError("Error reading the workflow", err.Error())
		return
	}
	state.Definition = types.StringValue(definition)
	state.Name = types.StringValue(w.Name)
	state.Description = stringOrNull(w.Description)
	published := publishedState(state.Published, w)
	if published {
		failed, err := r.publishFailed(ctx, w.ID, state.Published.ValueBool())
		if err != nil {
			addAPIError(&resp.Diagnostics, "reading the workflow's publication status", err)
			return
		}
		published = !failed
	}
	state.Published = types.BoolValue(published)
	state.Archived = types.BoolValue(w.IsArchived)
	state.ProjectID = types.StringValue(w.ProjectID())
	state.FolderID = types.StringNull()
	if w.ParentFolder != nil {
		state.FolderID = stringOrNull(w.ParentFolder.ID)
	}
	if !state.TagIDs.IsNull() {
		ids := make([]string, 0, len(w.Tags))
		for _, t := range w.Tags {
			ids = append(ids, t.ID)
		}
		set, diags := types.SetValueFrom(ctx, types.StringType, ids)
		resp.Diagnostics.Append(diags...)
		state.TagIDs = set
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *workflowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workflowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	fail := func(action string, err error) { addAPIError(&resp.Diagnostics, action, err) }

	current, err := r.client.GetWorkflow(ctx, id)
	if err != nil {
		fail("reading the workflow", err)
		return
	}
	// n8n refuses to update an archived workflow.
	if current.IsArchived {
		if err := r.client.UnarchiveWorkflow(ctx, id); err != nil {
			fail("restoring the archived workflow", err)
			return
		}
	}
	if !plan.ProjectID.IsUnknown() && plan.ProjectID.ValueString() != current.ProjectID() {
		if err := r.client.TransferWorkflow(ctx, id, plan.ProjectID.ValueString()); err != nil {
			fail("moving the workflow to another project", err)
			return
		}
	}

	body, err := updateBody(plan, state, current)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("definition"), "Invalid workflow definition", err.Error())
		return
	}
	if err := r.client.UpdateWorkflow(ctx, id, body, plan.Published.ValueBool()); err != nil {
		fail("updating the workflow", err)
		return
	}
	if !plan.TagIDs.IsNull() && !plan.TagIDs.Equal(state.TagIDs) {
		if !r.setTags(ctx, plan, &resp.Diagnostics) {
			return
		}
	}

	if current, err = r.client.GetWorkflow(ctx, id); err != nil {
		fail("reading the updated workflow", err)
		return
	}
	plan.ProjectID = types.StringValue(current.ProjectID())
	switch {
	// A version can be active although its triggers failed to start. The state
	// then says unpublished, and only publishing again starts them.
	case plan.Published.ValueBool() && (current.ActiveVersionID != current.VersionID || !state.Published.ValueBool()):
		if !r.publish(ctx, id, &resp.Diagnostics) {
			// Everything else is applied. Read finds out what is live.
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
	case plan.Published.ValueBool():
		if !r.waitPublished(ctx, id, &resp.Diagnostics) {
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
	case current.ActiveVersionID != "":
		if err := r.client.UnpublishWorkflow(ctx, id); err != nil {
			fail("unpublishing the workflow", err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func updateBody(plan, state workflowModel, current *client.Workflow) (map[string]any, error) {
	body, err := normalizeDefinition(plan.Definition.ValueString())
	if err != nil {
		return nil, err
	}
	body["nodes"] = carryNodeIDs(body["nodes"].([]any), current.Nodes)
	// n8n keeps a section that is left out, so one removed from the
	// configuration has to be emptied explicitly.
	if old, err := normalizeDefinition(state.Definition.ValueString()); err == nil {
		empty := map[string]any{"nodeGroups": []any{}, "pinData": map[string]any{}}
		maps.DeleteFunc(empty, func(k string, _ any) bool {
			_, had := old[k]
			_, has := body[k]
			return !had || has
		})
		maps.Copy(body, empty)
	}
	body["name"] = plan.Name.ValueString()
	body["description"] = plan.Description.ValueString()
	if !plan.FolderID.Equal(state.FolderID) {
		body["parentFolderId"] = plan.FolderID.ValueStringPointer()
	}
	return body, nil
}

func (r *workflowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.unpublishAndDelete(ctx, id.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the workflow", err)
	}
}

// unpublishAndDelete handles live workflows, which n8n refuses to delete. It
// also refuses while the triggers are still being stopped in the background.
func (r *workflowResource) unpublishAndDelete(ctx context.Context, id string) error {
	err := r.client.DeleteWorkflow(ctx, id)
	if !client.IsConflict(err) {
		return err
	}
	if err := r.client.UnpublishWorkflow(ctx, id); err != nil {
		return err
	}
	deadline := time.Now().Add(publishTimeout)
	for {
		err = r.client.DeleteWorkflow(ctx, id)
		if !client.IsConflict(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(publishInterval):
		}
	}
}

func (r *workflowResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *workflowResource) setTags(ctx context.Context, m workflowModel, diags *diag.Diagnostics) bool {
	var ids []string
	diags.Append(m.TagIDs.ElementsAs(ctx, &ids, false)...)
	if diags.HasError() {
		return false
	}
	if err := r.client.SetWorkflowTags(ctx, m.ID.ValueString(), ids); err != nil {
		addAPIError(diags, "setting the workflow's tags", err)
		return false
	}
	return true
}

func (r *workflowResource) publish(ctx context.Context, id string, diags *diag.Diagnostics) bool {
	if err := r.client.PublishWorkflow(ctx, id); err != nil {
		addAPIError(diags, "publishing the workflow", err)
		return false
	}
	return r.waitPublished(ctx, id, diags)
}

// publishFailed reports whether an active version has to be published again. A
// partly running workflow that Terraform did not publish still counts as live,
// so that a configuration with published = false takes it down.
func (r *workflowResource) publishFailed(ctx context.Context, id string, wanted bool) (bool, error) {
	s, err := r.client.WorkflowPublicationStatus(ctx, id)
	if client.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.Status == "failed" || (s.Status == "partial" && wanted), nil
}

// waitPublished waits for the triggers, which n8n starts in the background.
func (r *workflowResource) waitPublished(ctx context.Context, id string, diags *diag.Diagnostics) bool {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	for {
		s, err := r.client.WorkflowPublicationStatus(ctx, id)
		// Instances that publish synchronously have no status to report.
		if client.IsNotFound(err) {
			return true
		}
		if err != nil {
			addAPIError(diags, "waiting for the workflow to go live", err)
			return false
		}
		switch s.Status {
		case "published":
			return true
		case "failed", "partial":
			diags.AddError("Error publishing the workflow",
				fmt.Sprintf("n8n could not start all triggers (status %q): %s", s.Status, s.ErrorMessage))
			return false
		}
		select {
		case <-ctx.Done():
			diags.AddError("Error publishing the workflow",
				fmt.Sprintf("The workflow is still not live after %s (status %q).", publishTimeout, s.Status))
			return false
		case <-time.After(publishInterval):
		}
	}
}

func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}
