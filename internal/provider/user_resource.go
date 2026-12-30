package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const (
	roleMember   = "global:member"
	roleChatUser = "global:chatUser"
)

var emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+$`)

// inviteMutex keeps the check for an existing user and the invite together.
// n8n reports success for a second invite to the same email, so two resources
// created at the same time could otherwise share one account.
var inviteMutex sync.Mutex

type userResource struct {
	client *client.Client
}

type userModel struct {
	ID                  types.String `tfsdk:"id"`
	Email               types.String `tfsdk:"email"`
	Role                types.String `tfsdk:"role"`
	IsPending           types.Bool   `tfsdk:"is_pending"`
	TransferToProjectID types.String `tfsdk:"transfer_to_project_id"`
}

func newUserResource() resource.Resource { return &userResource{} }

func (r *userResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (r *userResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A user of the n8n instance. Creating it invites the person.\n\n" +
			"n8n sends the invite by email if a mail server is configured. Otherwise, copy the invite link in n8n under " +
			"**Settings > Users**. The link is a secret, so this resource does not expose it.\n\n" +
			"An email that already has an account is refused; import that user instead. " +
			"Destroying this resource deletes the account and, unless `transfer_to_project_id` is set, " +
			"the user's workflows and credentials with it.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"email": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Email address. Upper and lower case do not matter. It cannot be changed, " +
					"because replacing the user would delete their workflows and credentials.",
				Validators:    []validator.String{stringvalidator.RegexMatches(emailPattern, "must be an email address")},
				PlanModifiers: []planmodifier.String{ignoreEmailCase{}},
			},
			"role": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(roleMember),
				MarkdownDescription: "`global:member` or `global:chatUser`. Defaults to `global:member`. " +
					"It cannot be changed, because n8n needs a paid licence for that, as it does for inviting admins.",
				Validators: []validator.String{stringvalidator.OneOf(roleMember, roleChatUser)},
			},
			"is_pending": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the person has yet to accept the invite.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"transfer_to_project_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Project that receives the user's workflows and credentials when the user is deleted. " +
					"Without it they are deleted too, with everything else in the user's personal project. " +
					"Apply this setting before you destroy the user.",
				Validators: projectIDValidators(),
			},
		},
	}
}

func (r *userResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *userResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}
	var state, plan userModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.Plan.Raw.IsNull() {
		if state.TransferToProjectID.IsNull() {
			resp.Diagnostics.AddWarning("The user's workflows and credentials will be deleted",
				fmt.Sprintf("Deleting %s also deletes the workflows and credentials in their personal project, "+
					"and everything else in it, such as data tables. "+
					"To keep them, set transfer_to_project_id and apply that before you remove the user.", state.Email.ValueString()))
		}
		return
	}
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		refuseUserChanges(state, plan, &resp.Diagnostics)
	}
}

func refuseUserChanges(state, plan userModel, diags *diag.Diagnostics) {
	if !plan.Email.IsUnknown() && !strings.EqualFold(plan.Email.ValueString(), state.Email.ValueString()) {
		diags.AddAttributeError(path.Root("email"), "The user's email cannot be changed",
			fmt.Sprintf("In n8n the email is %[1]q. The API cannot change it, and replacing the user would delete their "+
				"workflows and credentials. Set email to %[1]q. For a new account, add another n8n_user, "+
				"and remove this one after setting its transfer_to_project_id.", state.Email.ValueString()))
	}
	if !plan.Role.IsUnknown() && !plan.Role.Equal(state.Role) {
		diags.AddAttributeError(path.Root("role"), "The user's role cannot be changed",
			fmt.Sprintf("In n8n the role is %[1]q. Changing it needs a paid n8n licence, and replacing the user would delete "+
				"their workflows and credentials. Set role to %[1]q. If this resource does not accept that role, "+
				"add role to ignore_changes in a lifecycle block.", state.Role.ValueString()))
	}
}

func (r *userResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan userModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	inviteMutex.Lock()
	defer inviteMutex.Unlock()

	email := plan.Email.ValueString()
	existing, err := r.client.GetUser(ctx, email)
	if err == nil {
		resp.Diagnostics.AddAttributeError(path.Root("email"), "The user already exists",
			fmt.Sprintf("n8n already has an account for %s. To manage it with Terraform, import it: "+
				"terraform import n8n_user.<name> %s\n\nAfter that, destroying the resource deletes the account.", email, existing.ID))
		return
	}
	if !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "checking whether the user exists", err)
		return
	}
	invited, err := r.client.InviteUser(ctx, email, plan.Role.ValueString())
	if invited == nil {
		addAPIError(&resp.Diagnostics, "inviting the user", err)
		return
	}
	if err != nil {
		// An error would taint the resource, and the next apply would delete an
		// account that may be in use by then.
		resp.Diagnostics.AddWarning("The invite was not sent",
			fmt.Sprintf("n8n created the user %s but could not send the invite: %s\n\n"+
				"Send it again, or copy the invite link, in n8n under Settings > Users.", email, err))
	}
	plan.ID = types.StringValue(invited.ID)
	plan.IsPending = types.BoolValue(invited.IsPending)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *userResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	u, err := r.client.GetUser(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the user", err)
		return
	}
	// An import may have put the email here.
	state.ID = types.StringValue(u.ID)
	// n8n stores the address in lower case.
	if !strings.EqualFold(state.Email.ValueString(), u.Email) {
		state.Email = types.StringValue(u.Email)
	}
	state.Role = types.StringValue(u.Role)
	state.IsPending = types.BoolValue(u.IsPending)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update only stores transfer_to_project_id, which n8n does not know about.
func (r *userResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state userModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The plan could not check values that were unknown at that time.
	refuseUserChanges(state, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *userResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteUser(ctx, state.ID.ValueString(), state.TransferToProjectID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the user", err)
	}
}

func (r *userResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

type ignoreEmailCase struct{}

func (ignoreEmailCase) Description(context.Context) string {
	return "Ignores differences between upper and lower case."
}

func (m ignoreEmailCase) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (ignoreEmailCase) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if strings.EqualFold(req.PlanValue.ValueString(), req.StateValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}
