package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

type agentResource struct {
	client *client.Client
}

type agentModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Config         types.String `tfsdk:"config"`
	Tools          types.String `tfsdk:"tools"`
	AvailableInMCP types.Bool   `tfsdk:"available_in_mcp"`
	Published      types.Bool   `tfsdk:"published"`
	Archived       types.Bool   `tfsdk:"archived"`
	ProjectID      types.String `tfsdk:"project_id"`
}

func newAgentResource() resource.Resource { return &agentResource{} }

func (r *agentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent"
}

func (r *agentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An AI agent.\n\n" +
			"The plan shows everything that somebody changes or adds in n8n, such as a tool, a skill or a channel. " +
			"Applying it removes what `config` does not have, so copy additions that you want to keep into `config` first.\n\n" +
			"To get the JSON of an agent that was built in n8n, import it and run `terraform state show`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Agent name, from `name` in `config`.",
			},
			"config": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Agent configuration as JSON. `name`, `model` and `instructions` are required; an empty `model` " +
					"makes a draft that cannot be published. Optional keys include `credential` (a credential ID), `description`, `tools`, " +
					"`skills`, `integrations`, `mcpServers`, `memory` and `config`. n8n drops keys that it does not know; the provider then " +
					"shows a warning with their names. A reference to something that does not exist is an error. " +
					"`personalisation`, the icon and colours, is left alone unless it is set here.",
				Validators:    []validator.String{jsonValidator{"agent configuration", decodeConfig}},
				PlanModifiers: []planmodifier.String{ignoreFormatting{same: sameConfig}},
			},
			"tools": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Source text of custom tools as a JSON object: tool ID to an object with `code` and `descriptor`. " +
					"Every tool must also be in `config`, as `{ type = \"custom\", id = \"...\" }` in its `tools`. n8n accepts custom tools only " +
					"when it creates the agent: they can be removed later, but not added or changed. When omitted, they are left alone, " +
					"unless an entry is removed from `tools` in `config`: n8n then deletes that tool.",
				Validators:    []validator.String{jsonValidator{"tool map", decodeTools}},
				PlanModifiers: []planmodifier.String{ignoreFormatting{same: sameJSON}},
			},
			"available_in_mcp": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Whether MCP clients can use the agent. n8n accepts this only when it creates the agent; " +
					"change it in n8n later. n8n's default is `false`.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"published": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Whether the agent is live. Needs a `model` and a `credential` in `config`. " +
					"Changes to a published agent go live on apply. n8n keeps a copy of each skill in the published agent: after a skill " +
					"changed, the next plan shows `published` as a change, and applying it makes the new skill live. Defaults to `false`.",
			},
			"archived": schema.BoolAttribute{
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether somebody archived the agent in n8n. Apply restores an archived agent.",
			},
			"project_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Project that owns the agent. Defaults to the personal project of the API key's owner. " +
					"n8n cannot move an agent to another project.",
				Validators:    projectIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *agentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *agentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m agentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	checkToolReferences(m, &resp.Diagnostics)
}

// checkToolReferences compares both places that name custom tools. n8n deletes a
// tool without a reference at the next update, and drops a reference without a tool.
func checkToolReferences(m agentModel, diags *diag.Diagnostics) {
	if m.Config.IsUnknown() || m.Tools.IsNull() || m.Tools.IsUnknown() {
		return
	}
	config, errConfig := decodeConfig(m.Config.ValueString())
	tools, errTools := decodeTools(m.Tools.ValueString())
	if errConfig != nil || errTools != nil {
		return
	}
	used := customToolIDs(config)
	var unused, missing []string
	for id := range tools {
		if !slices.Contains(used, id) {
			unused = append(unused, id)
		}
	}
	for _, id := range used {
		if _, ok := tools[id]; !ok {
			missing = append(missing, id)
		}
	}
	slices.Sort(unused)
	if len(unused) > 0 {
		diags.AddAttributeError(path.Root("tools"), "Custom tool without a reference",
			fmt.Sprintf("n8n deletes a custom tool that the configuration does not refer to. Add an entry with type \"custom\" to "+
				"tools in config for each of these, or remove them here: %s.", quoteAll(unused)))
	}
	if len(missing) > 0 {
		diags.AddAttributeError(path.Root("config"), "Custom tool without source text",
			fmt.Sprintf("The configuration refers to custom tools that are not in the tools attribute: %s.", quoteAll(missing)))
	}
}

func (r *agentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan agentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	config, err := decodeConfig(plan.Config.ValueString())
	if !plan.Config.IsUnknown() && err == nil {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("name"), config["name"])...)
	}
	if req.State.Raw.IsNull() {
		return
	}
	var state agentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	saved, diags := loadAgentCopy(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	checkCreateOnly(state, plan, &resp.Diagnostics)
	if !saved.Found {
		return
	}
	old, errOld := decodeObject(state.Config.ValueString())
	if errOld != nil {
		return
	}
	if plan.Config.IsUnknown() {
		if names := unlistedKeys(old, requiredKeys); len(names) > 0 {
			resp.Diagnostics.AddAttributeWarning(path.Root("config"), "Parts of the agent may be removed",
				fmt.Sprintf("The agent in n8n has these, and Terraform did not write its current configuration: %s. The new config is not known "+
					"until apply, so this plan cannot show which of them are missing there. Applying it removes those that are.", quoteAll(names)))
		}
		return
	}
	if err != nil {
		return
	}
	if names := unlistedKeys(old, config); len(names) > 0 {
		resp.Diagnostics.AddAttributeWarning(path.Root("config"), "Parts of the agent will be removed",
			fmt.Sprintf("The agent in n8n has these, but config does not: %s. Applying this plan removes them from the agent. "+
				"To keep them, copy them into config.", quoteAll(names)))
	}
}

// checkCreateOnly reports changes that the API has no call for. Unknown values
// are checked again during apply.
func checkCreateOnly(state, plan agentModel, diags *diag.Diagnostics) {
	// -replace would stop at the same error, because Terraform plans the change first.
	const replace = " To delete the agent and create it anew, with everything that belongs to it, run \"terraform taint\" " +
		"(or \"tofu taint\") with the address of this resource, then apply. To only delete it, remove it from the configuration."
	if !plan.ProjectID.IsUnknown() && !plan.ProjectID.Equal(state.ProjectID) {
		diags.AddAttributeError(path.Root("project_id"), "The agent's project cannot be changed",
			fmt.Sprintf("n8n cannot move an agent from project %s to %s.", state.ProjectID.ValueString(), plan.ProjectID.ValueString())+replace)
	}
	if !plan.AvailableInMCP.IsUnknown() && !plan.AvailableInMCP.Equal(state.AvailableInMCP) {
		diags.AddAttributeError(path.Root("available_in_mcp"), "The agent's MCP access cannot be changed",
			fmt.Sprintf("n8n's API sets this only when it creates the agent. Set it to %t in n8n, or change the configuration to match n8n.",
				plan.AvailableInMCP.ValueBool())+replace)
	}
	if plan.Tools.IsUnknown() || plan.Tools.IsNull() {
		return
	}
	old := state.Tools.ValueString()
	if state.Tools.IsNull() {
		old = "{}"
	}
	changed, err := changedTools(old, plan.Tools.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("tools"), "Invalid tool map", err.Error())
		return
	}
	if len(changed) > 0 {
		diags.AddAttributeError(path.Root("tools"), "Custom tools cannot be added or changed",
			fmt.Sprintf("n8n's API accepts custom tools only when it creates the agent. These are new or differ from the ones in n8n: %s. "+
				"Edit them in n8n and copy the result here, or omit tools to leave them alone.", quoteAll(changed))+replace)
	}
}

const agentCopyKey = "copy"

// agentCopy is what n8n returned when the state's config was determined.
type agentCopy struct {
	Config map[string]any `json:"config"`
	// Found marks a config that was read from n8n, by an import or after
	// somebody changed the agent, and not written by Terraform.
	Found bool `json:"found"`
}

type privateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func loadAgentCopy(ctx context.Context, private privateReader) (agentCopy, diag.Diagnostics) {
	var out agentCopy
	b, diags := private.GetKey(ctx, agentCopyKey)
	if diags.HasError() || len(b) == 0 {
		return out, diags
	}
	v, err := decodeObject(string(b))
	if err != nil {
		diags.AddError("Invalid private state of the agent", err.Error())
		return out, diags
	}
	out.Config, _ = v["config"].(map[string]any)
	out.Found, _ = v["found"].(bool)
	return out, diags
}

func saveAgentCopy(ctx context.Context, private privateWriter, c agentCopy) diag.Diagnostics {
	b, err := json.Marshal(c)
	if err != nil {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Error storing the agent", err.Error())}
	}
	return private.SetKey(ctx, agentCopyKey, b)
}

func (r *agentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan agentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	checkToolReferences(plan, &resp.Diagnostics)
	config, err := decodeConfig(plan.Config.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("config"), "Invalid agent configuration", err.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.AgentCreate{Name: config["name"].(string), Config: config, ProjectID: plan.ProjectID.ValueString()}
	if !plan.AvailableInMCP.IsUnknown() {
		in.AvailableInMCP = plan.AvailableInMCP.ValueBoolPointer()
	}
	if !plan.Tools.IsNull() {
		if in.Tools, err = decodeTools(plan.Tools.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("tools"), "Invalid tool map", err.Error())
			return
		}
	}
	a, err := r.client.CreateAgent(ctx, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the agent", err)
		return
	}
	// Recorded at once, so that a failure below does not orphan the agent.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), a.ID)...)
	if !reportNotKept(config, a.Config, &resp.Diagnostics) {
		return
	}
	if plan.Published.ValueBool() {
		if err := r.client.PublishAgent(ctx, a.ID); err != nil {
			addAPIError(&resp.Diagnostics, "publishing the agent", err)
			return
		}
	}
	plan.ID = types.StringValue(a.ID)
	plan.Name = types.StringValue(a.Name)
	plan.ProjectID = types.StringValue(a.ProjectID)
	plan.AvailableInMCP = types.BoolValue(a.AvailableInMCP)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(saveAgentCopy(ctx, resp.Private, agentCopy{Config: a.Config})...)
}

// reportNotKept compares what was sent with what n8n stored, because n8n drops
// what it does not accept without saying so.
func reportNotKept(configured, stored map[string]any, diags *diag.Diagnostics) bool {
	if names := droppedKeys(configured, stored); len(names) > 0 {
		diags.AddAttributeWarning(path.Root("config"), "n8n ignored parts of the agent configuration",
			fmt.Sprintf("This version of n8n does not know these keys and dropped them: %s.", quoteAll(names)))
	}
	if names := lostReferences(configured, stored); len(names) > 0 {
		diags.AddAttributeError(path.Root("config"), "n8n did not accept parts of the agent configuration",
			fmt.Sprintf("The agent was saved, but without the value of: %s. n8n does this without an error when a credential, skill, "+
				"tool or agent does not exist or the API key's owner cannot use it, and when credential is set without a model.", quoteAll(names)))
		return false
	}
	return true
}

func (r *agentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state agentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	saved, diags := loadAgentCopy(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client.GetAgent(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the agent", err)
		return
	}
	config, err := reconcileConfig(state.Config.ValueString(), saved.Config, a.Config)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the agent", err.Error())
		return
	}
	// An import has no configuration to say whether tools are managed.
	imported := state.Config.IsNull()
	if len(a.Tools) > 0 && imported || !state.Tools.IsNull() {
		tools, err := reconcileTools(state.Tools.ValueString(), a.Tools)
		if err != nil {
			resp.Diagnostics.AddError("Error reading the agent's tools", err.Error())
			return
		}
		state.Tools = types.StringValue(tools)
	}
	if config != state.Config.ValueString() {
		resp.Diagnostics.Append(saveAgentCopy(ctx, resp.Private, agentCopy{Config: a.Config, Found: true})...)
	}
	state.Config = types.StringValue(config)
	state.Name = types.StringValue(a.Name)
	state.AvailableInMCP = types.BoolValue(a.AvailableInMCP)
	published := publishedVersion(state.Published, a.VersionID, a.ActiveVersionID)
	if published && state.Published.ValueBool() {
		current, err := r.liveSkillsAreCurrent(ctx, a)
		if err != nil {
			addAPIError(&resp.Diagnostics, "comparing the skills of the published agent", err)
			return
		}
		published = current
	}
	state.Published = types.BoolValue(published)
	state.Archived = types.BoolValue(a.IsArchived)
	state.ProjectID = types.StringValue(a.ProjectID)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// liveSkillsAreCurrent compares the copies of the skills in the published
// version with the skills themselves. n8n renews the copies only on publishing.
func (r *agentResource) liveSkillsAreCurrent(ctx context.Context, a *client.Agent) (bool, error) {
	if isBlankJSON(a.Config["skills"]) {
		return true, nil
	}
	live, err := r.client.GetAgentVersion(ctx, a.ID, a.ActiveVersionID)
	if err != nil {
		return false, err
	}
	pinned := pinnedSkillIDs(live.Config)
	for id, used := range live.Skills {
		if slices.Contains(pinned, id) {
			continue
		}
		s, err := r.client.GetSkill(ctx, id)
		// A key without access to skills can still manage agents.
		if client.IsForbidden(err) || client.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if s.Name != used.Name || s.Description != used.Description || s.Instructions != used.Instructions ||
			!sameReferences(s.References, used.References) {
			return false, nil
		}
	}
	return true, nil
}

func sameReferences(a, b []client.SkillReference) bool {
	byPath := func(x, y client.SkillReference) int { return strings.Compare(x.Path, y.Path) }
	return slices.Equal(slices.SortedFunc(slices.Values(a), byPath), slices.SortedFunc(slices.Values(b), byPath))
}

func reconcileTools(prior string, remote map[string]any) (string, error) {
	if prior != "" {
		configured, err := decodeObject(prior)
		if err != nil {
			return "", err
		}
		if len(configured) == len(remote) && sameRemote(remote, configured) {
			return prior, nil
		}
	}
	if remote == nil {
		return "{}", nil
	}
	b, err := json.Marshal(remote)
	return string(b), err
}

func (r *agentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state agentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	saved, diags := loadAgentCopy(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	checkCreateOnly(state, plan, &resp.Diagnostics)
	checkToolReferences(plan, &resp.Diagnostics)
	config, err := decodeConfig(plan.Config.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("config"), "Invalid agent configuration", err.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	current, err := r.client.GetAgent(ctx, id)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the agent", err)
		return
	}
	// The update empties what the configuration does not have, so everything in
	// n8n must have been in the plan.
	seen, err := reconcileConfig(state.Config.ValueString(), saved.Config, current.Config)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the agent", err.Error())
		return
	}
	if seen != state.Config.ValueString() {
		addAgentConflict(&resp.Diagnostics)
		return
	}
	body := updateConfig(config, current.Config)
	if names := unattachedTools(current, state.Tools, plan.Tools); len(names) > 0 {
		old, err := decodeObject(state.Config.ValueString())
		if err != nil || !sameSection(old["tools"], config["tools"]) {
			resp.Diagnostics.AddAttributeError(path.Root("config"), "Custom tools would be deleted",
				fmt.Sprintf("The agent in n8n has custom tools that its configuration does not use: %s. n8n deletes them when the list of "+
					"tools changes, so nothing was changed. Add them to the agent in n8n and to config, or delete them in n8n.", quoteAll(names)))
			return
		}
		// n8n deletes them only if the list is sent.
		delete(body, "tools")
	}
	if current.IsArchived {
		if err := r.client.UnarchiveAgent(ctx, id); err != nil {
			addAPIError(&resp.Diagnostics, "restoring the archived agent", err)
			return
		}
	}
	a, err := r.client.UpdateAgent(ctx, id, body, current.ConfigHash)
	if client.IsConflict(err) {
		addAgentConflict(&resp.Diagnostics)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "updating the agent", err)
		return
	}
	if !reportNotKept(config, a.Config, &resp.Diagnostics) {
		return
	}
	plan.Name = types.StringValue(a.Name)
	plan.ProjectID = types.StringValue(a.ProjectID)
	plan.AvailableInMCP = types.BoolValue(a.AvailableInMCP)
	resp.Diagnostics.Append(saveAgentCopy(ctx, resp.Private, agentCopy{Config: a.Config})...)
	switch {
	case plan.Published.ValueBool():
		// Without a change n8n does nothing, but it notices changed skills, which
		// the version IDs do not show. On failure everything else is applied. Read finds out what is live.
		if err := r.client.PublishAgent(ctx, id); err != nil {
			addAPIError(&resp.Diagnostics, "publishing the agent", err)
		}
	case !plan.Published.ValueBool() && a.ActiveVersionID != "":
		if err := r.client.UnpublishAgent(ctx, id); err != nil {
			addAPIError(&resp.Diagnostics, "unpublishing the agent", err)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func addAgentConflict(diags *diag.Diagnostics) {
	diags.AddError("The agent was changed in n8n",
		"Somebody changed the agent's configuration after Terraform read it, so nothing was overwritten. Plan again to see the change.")
}

func (r *agentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteAgent(ctx, id.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the agent", err)
	}
}

func (r *agentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
