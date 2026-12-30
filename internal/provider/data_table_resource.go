package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const (
	columnString  = "string"
	columnNumber  = "number"
	columnBoolean = "boolean"
	columnDate    = "date"
)

var (
	columnsPath      = path.Root("columns")
	columnObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{"name": types.StringType, "type": types.StringType}}

	columnNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)
	// n8n trims names, which would show up as a change in every plan.
	trimmedPattern = regexp.MustCompile(`(?s)^\S(.*\S)?$`)
)

type dataTableResource struct {
	client *client.Client
}

type dataTableModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	ProjectID types.String `tfsdk:"project_id"`
	Columns   []column     `tfsdk:"columns"`
}

func newDataTableResource() resource.Resource { return &dataTableResource{} }

func (r *dataTableResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_data_table"
}

func (r *dataTableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A data table, which workflows can read and write.\n\n" +
			"Columns are matched by name. Adding, removing and reordering them happens in place, and the other columns keep " +
			"their data. Renaming a column removes it and adds an empty one, and so does changing its type: " +
			"**the data in it is lost**. The plan warns about that.\n\n" +
			"Destroying the table deletes all its rows, including those that workflows wrote.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Table name, unique within its project.",
				Validators: []validator.String{
					stringvalidator.UTF8LengthBetween(1, 128),
					stringvalidator.RegexMatches(trimmedPattern, "must not start or end with a space"),
				},
			},
			"project_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Project that holds the table. Defaults to the personal project of the API key's owner. " +
					"n8n cannot move a table to another project, so this cannot be changed.",
				Validators:    projectIDValidators(),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"columns": schema.ListNestedAttribute{
				Required: true,
				MarkdownDescription: "Columns, in the order in which n8n shows them. n8n adds `id`, `createdAt` and `updatedAt` itself, " +
					"so these names are reserved.",
				Validators: []validator.List{columnNames{}},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Column name: up to 63 letters, digits and underscores, starting with a letter.",
							Validators: []validator.String{
								stringvalidator.LengthBetween(1, 63),
								stringvalidator.RegexMatches(columnNamePattern, "must start with a letter and contain only letters, digits and underscores"),
							},
						},
						"type": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Column type: `string`, `number`, `boolean` or `date`.",
							Validators:          []validator.String{stringvalidator.OneOf(columnString, columnNumber, columnBoolean, columnDate)},
						},
					},
				},
			},
		},
	}
}

func (r *dataTableResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (r *dataTableResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.String
	var planned types.List
	var old []column
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("project_id"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("project_id"), &after)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, columnsPath, &old)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, columnsPath, &planned)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !after.IsUnknown() && !after.Equal(before) {
		resp.Diagnostics.AddAttributeError(path.Root("project_id"), "The data table's project cannot be changed",
			fmt.Sprintf("n8n cannot move a data table from project %s to %s. Create a table in the other project, "+
				"copy the rows to it, and then remove this one.", before.ValueString(), after.ValueString()))
		return
	}
	if v, err := planned.ToTerraformValue(ctx); err != nil || !v.IsFullyKnown() {
		if len(old) > 0 {
			resp.Diagnostics.AddAttributeWarning(columnsPath, "Column data may be lost",
				"The columns are known only after apply. Every existing column that is then missing, or has another type, is deleted with its data.")
		}
		return
	}
	var updated []column
	resp.Diagnostics.Append(planned.ElementsAs(ctx, &updated, false)...)
	if names := droppedColumns(old, updated); len(names) > 0 {
		resp.Diagnostics.AddAttributeWarning(columnsPath, "Column data will be lost",
			fmt.Sprintf("These columns are deleted with all their data: %s. n8n cannot change a column's type, and a renamed "+
				"column is a new, empty one to Terraform. To keep the data when renaming, rename the column in n8n first.", quoteAll(names)))
	}
}

func quoteAll(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(quoted, ", ")
}

func (r *dataTableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dataTableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.DataTableCreate{Name: plan.Name.ValueString(), ProjectID: plan.ProjectID.ValueString()}
	for _, c := range plan.Columns {
		in.Columns = append(in.Columns, client.DataTableColumnIn{Name: c.Name, Type: c.Type})
	}
	created, err := r.client.CreateDataTable(ctx, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the data table", err)
		return
	}
	plan.ID = types.StringValue(created.ID)
	plan.ProjectID = types.StringValue(created.ProjectID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *dataTableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dataTableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.client.GetDataTable(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the data table", err)
		return
	}
	state.Name = types.StringValue(found.Name)
	state.ProjectID = types.StringValue(found.ProjectID)
	state.Columns = make([]column, 0, len(found.Columns))
	for _, c := range found.Columns {
		state.Columns = append(state.Columns, column{Name: c.Name, Type: c.Type})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *dataTableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state dataTableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	if !plan.Name.Equal(state.Name) {
		if err := r.client.RenameDataTable(ctx, id, plan.Name.ValueString()); err != nil {
			addAPIError(&resp.Diagnostics, "renaming the data table", err)
			return
		}
	}
	current, err := r.client.GetDataTable(ctx, id)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the data table's columns", err)
		return
	}
	steps := planColumns(current.Columns, plan.Columns)
	for _, s := range steps {
		if s.Op == deleteColumn && !slices.Contains(state.Columns, column{Name: s.Name, Type: s.Type}) {
			resp.Diagnostics.AddAttributeError(columnsPath, "The columns changed after the plan was made",
				fmt.Sprintf("Column %q (%s) was not there when Terraform read the table. Deleting it would lose its data "+
					"without a warning. Run plan again.", s.Name, s.Type))
			return
		}
	}
	for _, s := range steps {
		if err := r.applyColumnStep(ctx, id, s); err != nil {
			addAPIError(&resp.Diagnostics, fmt.Sprintf("changing column %q of the data table", s.Name), err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *dataTableResource) applyColumnStep(ctx context.Context, tableID string, s columnStep) error {
	switch s.Op {
	case addColumn:
		return r.client.AddColumn(ctx, tableID, s.Name, s.Type, s.Index)
	case moveColumn:
		return r.client.MoveColumn(ctx, tableID, s.ColumnID, s.Index)
	default:
		err := r.client.DeleteColumn(ctx, tableID, s.ColumnID)
		if client.IsNotFound(err) {
			return nil
		}
		return err
	}
}

func (r *dataTableResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteDataTable(ctx, id.ValueString()); err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the data table", err)
	}
}

func (r *dataTableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// columnNames ignores case, because the databases behind n8n do too.
type columnNames struct{}

func (columnNames) Description(context.Context) string {
	return "column names must be unique and not reserved, ignoring case"
}

func (v columnNames) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (columnNames) ValidateList(_ context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	seen := map[string]bool{}
	for i, e := range req.ConfigValue.Elements() {
		obj, ok := e.(types.Object)
		if !ok {
			continue
		}
		name, ok := obj.Attributes()["name"].(types.String)
		if !ok || name.IsNull() || name.IsUnknown() {
			continue
		}
		key := strings.ToLower(name.ValueString())
		if seen[key] {
			resp.Diagnostics.AddAttributeError(req.Path.AtListIndex(i).AtName("name"), "Duplicate column name",
				fmt.Sprintf("Column %q is used twice. n8n does not tell upper and lower case apart in column names.", name.ValueString()))
		}
		seen[key] = true
		if key == "id" || key == "createdat" || key == "updatedat" {
			resp.Diagnostics.AddAttributeError(req.Path.AtListIndex(i).AtName("name"), "Reserved column name",
				fmt.Sprintf("Column name %q is reserved: n8n adds id, createdAt and updatedAt to every table.", name.ValueString()))
		}
	}
}
