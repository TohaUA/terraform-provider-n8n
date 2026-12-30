package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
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
	scopeInstance = "instance"
	scopeProject  = "project"
	scopeUser     = "user"

	maxReferences      = 500
	maxReferenceLength = 1 << 20
)

type skillResource struct {
	client *client.Client
}

type skillModel struct {
	ID                   types.String              `tfsdk:"id"`
	Name                 types.String              `tfsdk:"name"`
	Description          types.String              `tfsdk:"description"`
	Instructions         types.String              `tfsdk:"instructions"`
	References           map[string]skillReference `tfsdk:"references"`
	Scope                types.String              `tfsdk:"scope"`
	ProjectID            types.String              `tfsdk:"project_id"`
	AvailableToAssistant types.Bool                `tfsdk:"available_to_assistant"`
	AvailableToMCP       types.Bool                `tfsdk:"available_to_mcp"`
	Source               types.String              `tfsdk:"source"`
}

type skillReference struct {
	Content       types.String `tfsdk:"content"`
	ContentBase64 types.String `tfsdk:"content_base64"`
}

func newSkillResource() resource.Resource { return &skillResource{} }

func (r *skillResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_skill"
}

func (r *skillResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	exactlyOneContent := stringvalidator.ExactlyOneOf(
		path.MatchRelative().AtParent().AtName("content"),
		path.MatchRelative().AtParent().AtName("content_base64"),
	)
	resp.Schema = schema.Schema{
		MarkdownDescription: "A skill: instructions, with optional files, that agents load when they need them.\n\n" +
			"Every change of the content saves a new version, and agents that follow the latest version use it at once. " +
			"n8n refuses to delete a skill that an agent still uses.\n\n" +
			"n8n does not allow changes to a skill while it syncs from GitHub.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Skill name, up to 128 characters. Two skills in the same scope cannot have names that " +
					"differ only in upper and lower case, spaces, `-` and `_`.",
				Validators: []validator.String{trimmed(), lengthAtMost(128)},
			},
			"description": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "What the skill is for, up to 1024 characters. Agents use it to decide when to load the skill.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1), lengthAtMost(1024)},
			},
			"instructions": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The instructions, usually Markdown, up to 65536 characters.",
				Validators: []validator.String{
					stringvalidator.RegexMatches(notBlankPattern, "must not be blank"),
					lengthAtMost(65536),
				},
			},
			"references": schema.MapNestedAttribute{
				Optional: true,
				MarkdownDescription: "Files of the skill, by their path inside the skill's folder, such as `docs/style.md`. " +
					"Files that somebody adds in n8n show as a change, because an update removes them.",
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(maxReferences),
					mapvalidator.KeysAre(lengthAtMost(512), referencePathValidator{}),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"content": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "Text of the file, up to 1048576 characters. Set either this or `content_base64`.",
							Validators:          []validator.String{exactlyOneContent, lengthAtMost(maxReferenceLength)},
						},
						"content_base64": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "Content of a binary file as base64, for example from `filebase64()`. The file can have up to 1 MiB.",
							Validators: []validator.String{
								stringvalidator.RegexMatches(base64Pattern, "must be base64"),
								lengthAtMost((maxReferenceLength + 2) / 3 * 4),
							},
						},
					},
				},
			},
			"scope": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "`instance` for a skill that every project can use, or `project`. " +
					"Changing it moves the skill.",
				Validators: []validator.String{stringvalidator.OneOf(scopeInstance, scopeProject)},
			},
			"project_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Project that owns the skill. Required for the scope `project`. Changing it moves the skill.",
				Validators:          projectIDValidators(),
			},
			"available_to_assistant": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether n8n's AI assistant can use the skill. Defaults to `false`.",
			},
			"available_to_mcp": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Whether MCP clients can use the skill. Defaults to `false`.",
			},
			"source": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "How the skill was created, such as `api`, `ui` or `github`. " +
					"It stays `github` after somebody stops the sync.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *skillResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *skillResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var scope, projectID types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("scope"), &scope)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("project_id"), &projectID)...)
	if !resp.Diagnostics.HasError() {
		checkProjectScope(scope, projectID, &resp.Diagnostics)
	}
}

func checkProjectScope(scope, projectID types.String, diags *diag.Diagnostics) {
	if scope.IsNull() || scope.IsUnknown() || projectID.IsUnknown() {
		return
	}
	at := path.Root("project_id")
	inProject := scope.ValueString() == scopeProject
	if inProject && projectID.IsNull() {
		diags.AddAttributeError(at, "Missing project", "project_id is required when scope is \"project\".")
	}
	if !inProject && !projectID.IsNull() {
		diags.AddAttributeError(at, "Unexpected project",
			fmt.Sprintf("project_id belongs to the scope \"project\", but scope is %q.", scope.ValueString()))
	}
}

// skillHashKey keeps the hash of the skill that the plan was made from. n8n
// refuses an update if the skill has another one by then.
const skillHashKey = "skill_hash" // secret-scan: allow

type privateState interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func saveSkillHash(ctx context.Context, private privateState, s *client.Skill, diags *diag.Diagnostics) {
	b, err := json.Marshal(s.SkillHash)
	if err != nil {
		diags.AddError("Error saving the version of the skill", err.Error())
		return
	}
	diags.Append(private.SetKey(ctx, skillHashKey, b)...)
}

func (r *skillResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan skillModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateSkill(ctx, plan.toClient())
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the skill", err)
		return
	}
	plan.ID = types.StringValue(created.ID)
	plan.Source = types.StringValue(created.Source)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	saveSkillHash(ctx, resp.Private, created, &resp.Diagnostics)
}

func (r *skillResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state skillModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.client.GetSkill(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the skill", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, skillFromClient(found, state.References))...)
	saveSkillHash(ctx, resp.Private, found, &resp.Diagnostics)
}

func (r *skillResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan skillModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	stored, diags := req.Private.GetKey(ctx, skillHashKey)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := plan.toClient()
	if err := json.Unmarshal(stored, &in.SkillHash); err != nil {
		resp.Diagnostics.AddError("Error updating the skill",
			"The state does not say which version of the skill the plan was made from. Run a plan with refresh and apply it.")
		return
	}
	updated, err := r.client.UpdateSkill(ctx, plan.ID.ValueString(), in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "updating the skill", explainSkillRefusal(err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	saveSkillHash(ctx, resp.Private, updated, &resp.Diagnostics)
}

func explainSkillRefusal(err error) error {
	switch msg := err.Error(); {
	case client.IsConflict(err) && strings.Contains(msg, "changed somewhere else"):
		return fmt.Errorf("%w\n\nNothing was overwritten. Run the plan again to see what changed", err)
	// The source field does not tell: it stays "github" after the sync was stopped.
	case strings.Contains(msg, "is synced from"):
		return fmt.Errorf("%w\n\nTo keep the skill in Terraform, use the content that n8n has, or list the attributes that come "+
			"from the sync in ignore_changes. To edit it here, stop the sync in n8n first", err)
	}
	return err
}

func (r *skillResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteSkill(ctx, id.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the skill", err)
	}
}

func (r *skillResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m skillModel) toClient() client.Skill {
	s := client.Skill{
		Name:                 m.Name.ValueString(),
		Description:          m.Description.ValueString(),
		Instructions:         m.Instructions.ValueString(),
		Scope:                m.Scope.ValueString(),
		ProjectID:            m.ProjectID.ValueStringPointer(),
		AvailableToAssistant: m.AvailableToAssistant.ValueBool(),
		AvailableToMCP:       m.AvailableToMCP.ValueBool(),
	}
	for p, ref := range m.References {
		out := client.SkillReference{Path: p, Content: ref.Content.ValueString()}
		if !ref.ContentBase64.IsNull() {
			out.Content, out.IsBinary = ref.ContentBase64.ValueString(), true
		}
		s.References = append(s.References, out)
	}
	return s
}

// skillFromClient needs the known references, because n8n does not distinguish
// an empty map from none.
func skillFromClient(s *client.Skill, known map[string]skillReference) skillModel {
	m := skillModel{
		ID:                   types.StringValue(s.ID),
		Name:                 types.StringValue(s.Name),
		Description:          types.StringValue(s.Description),
		Instructions:         types.StringValue(s.Instructions),
		Scope:                types.StringValue(s.Scope),
		ProjectID:            types.StringPointerValue(s.ProjectID),
		AvailableToAssistant: types.BoolValue(s.AvailableToAssistant),
		AvailableToMCP:       types.BoolValue(s.AvailableToMCP),
		Source:               types.StringValue(s.Source),
	}
	if len(s.References) > 0 || (known != nil && len(known) == 0) {
		m.References = map[string]skillReference{}
	}
	for _, ref := range s.References {
		if ref.IsBinary {
			m.References[ref.Path] = skillReference{ContentBase64: types.StringValue(ref.Content)}
		} else {
			m.References[ref.Path] = skillReference{Content: types.StringValue(ref.Content)}
		}
	}
	return m
}

// base64Pattern is what n8n accepts. Go's decoder also takes line breaks.
var base64Pattern = regexp.MustCompile(`^(?:[0-9A-Za-z+/]{4})*(?:[0-9A-Za-z+/]{2}==|[0-9A-Za-z+/]{3}=)?$`)

// lengthAtMost counts the way n8n does: characters beyond U+FFFF, such as most
// emoji, count twice.
type lengthAtMost int

func (n lengthAtMost) Description(context.Context) string {
	return fmt.Sprintf("must have at most %d characters", int(n))
}

func (n lengthAtMost) MarkdownDescription(ctx context.Context) string { return n.Description(ctx) }

func (n lengthAtMost) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if got := len(utf16.Encode([]rune(req.ConfigValue.ValueString()))); got > int(n) {
		resp.Diagnostics.AddAttributeError(req.Path, "Text is too long",
			fmt.Sprintf("Attribute %s %s, got %d.", req.Path, n.Description(ctx), got))
	}
}

// notInPaths are characters that n8n refuses because people cannot see them.
var notInPaths = regexp.MustCompile(`[\x00-\x1f\x7f\\\x{200b}\x{200e}\x{200f}\x{202a}-\x{202e}\x{2060}-\x{2064}\x{2066}-\x{2069}\x{feff}]|^[A-Za-z]:`)

type referencePathValidator struct{}

func (referencePathValidator) Description(context.Context) string {
	return "must be the relative path of a file inside the skill's folder, such as docs/style.md, and not SKILL.md"
}

func (v referencePathValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v referencePathValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	p := req.ConfigValue.ValueString()
	segments := strings.Split(p, "/")
	valid := !notInPaths.MatchString(p) && !strings.EqualFold(segments[0], "SKILL.md")
	for _, s := range segments {
		valid = valid && s != "" && s != "." && s != ".."
	}
	if !valid {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid path", fmt.Sprintf("%q %s.", p, v.Description(ctx)))
	}
}
