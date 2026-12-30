package provider

import (
	"context"
	"fmt"
	"regexp"
	"unicode/utf16"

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

type tagResource struct {
	client *client.Client
}

type tagModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

func newTagResource() resource.Resource { return &tagResource{} }

func (r *tagResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_tag"
}

func (r *tagResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A workflow tag.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Tag name, unique in the instance. At most 24 characters.",
				// n8n reports a longer name as "Tag already exists".
				Validators: []validator.String{stringvalidator.UTF8LengthBetween(1, 24)},
			},
		},
	}
}

// projectIDValidators rejects n8n's alias, because n8n reports the real ID
// back and the two would never match.
func projectIDValidators() []validator.String {
	return []validator.String{stringvalidator.LengthAtLeast(1), stringvalidator.NoneOf(client.PersonalProject)}
}

// notSpace is any character that n8n does not trim. It trims Unicode spaces too.
const notSpace = `[^\s\v\p{Z}\x{FEFF}]`

var (
	surroundingSpace = regexp.MustCompile(`^[\s\v\p{Z}\x{FEFF}]+|[\s\v\p{Z}\x{FEFF}]+$`)
	notBlankPattern  = regexp.MustCompile(notSpace)
	trimmedPattern   = regexp.MustCompile(`(?s)^` + notSpace + `(.*` + notSpace + `)?$`)
)

// sameTrimmed reports whether n8n makes the same text of a and b by trimming it.
func sameTrimmed(a, b string) bool {
	return surroundingSpace.ReplaceAllString(a, "") == surroundingSpace.ReplaceAllString(b, "")
}

// notBlank is for text that n8n trims to nothing, which would be a change on
// every plan.
func notBlank() validator.String {
	return stringvalidator.RegexMatches(notBlankPattern, "must not be blank; leave it out instead")
}

// trimmed is for names that n8n trims, which would be a change on every plan.
func trimmed() validator.String {
	return stringvalidator.RegexMatches(trimmedPattern, "must not start or end with a space")
}

// textLength counts the way n8n does: characters beyond U+FFFF, such as most
// emoji, count twice.
func textLength(s string) int { return len(utf16.Encode([]rune(s))) }

// lengthAtMost limits the textLength.
type lengthAtMost int

func (n lengthAtMost) Description(context.Context) string {
	return fmt.Sprintf("must have at most %d characters", int(n))
}

func (n lengthAtMost) MarkdownDescription(ctx context.Context) string { return n.Description(ctx) }

func (n lengthAtMost) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if got := textLength(req.ConfigValue.ValueString()); got > int(n) {
		resp.Diagnostics.AddAttributeError(req.Path, "Text is too long",
			fmt.Sprintf("Attribute %s %s, got %d.", req.Path, n.Description(ctx), got))
	}
}

func idAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: "ID assigned by n8n.",
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func (r *tagResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *tagResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan tagModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tag, err := r.client.CreateTag(ctx, plan.Name.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the tag", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, tagModel{types.StringValue(tag.ID), types.StringValue(tag.Name)})...)
}

func (r *tagResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state tagModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tag, err := r.client.GetTag(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the tag", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, tagModel{types.StringValue(tag.ID), types.StringValue(tag.Name)})...)
}

func (r *tagResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan tagModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tag, err := r.client.UpdateTag(ctx, plan.ID.ValueString(), plan.Name.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "updating the tag", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, tagModel{plan.ID, types.StringValue(tag.Name)})...)
}

func (r *tagResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state tagModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteTag(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the tag", err)
	}
}

func (r *tagResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
