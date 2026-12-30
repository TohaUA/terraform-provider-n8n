package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

type dataTableRowResource struct {
	client *client.Client
}

type dataTableRowModel struct {
	ID          types.String            `tfsdk:"id"`
	DataTableID types.String            `tfsdk:"data_table_id"`
	Values      map[string]types.String `tfsdk:"values"`
	CreatedAt   types.String            `tfsdk:"created_at"`
}

func newDataTableRowResource() resource.Resource { return &dataTableRowResource{} }

func (r *dataTableRowResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_data_table_row"
}

func (r *dataTableRowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One row of a data table, for seed data and small lookup tables.\n\n" +
			"Only the columns named in `values` are managed. Workflows may fill the others.\n\n" +
			"An import cannot know which columns you want to manage, so the first plan shows every filled column that is not in " +
			"`values` as removed. Applying it only stops managing those columns; their values stay in n8n.\n\n" +
			"When the type of a column changes, n8n empties the column in every row. The next plan then shows the lost values, " +
			"and applying it writes them again.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute(),
			"data_table_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Table that holds the row. Changing it deletes the row and creates it in the other table.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"values": schema.MapAttribute{
				Required:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Values by column name, written as strings. A `number` column takes a decimal number, " +
					"a `boolean` column `true` or `false`, and a `date` column `2026-01-02` or `2026-01-02T15:04:05Z`. " +
					"`null` empties the column, and so does removing it from the map. " +
					"n8n rounds numbers to double precision and cuts dates off after the milliseconds.",
			},
			"created_at": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "When n8n created the row. n8n can give the ID of a deleted row to a new one, " +
					"so the provider uses this to recognise its own row.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *dataTableRowResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

// importedKey marks a row whose state still names all filled columns, because an
// import cannot see the configuration.
const importedKey = "imported" // secret-scan: allow

func (r *dataTableRowResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	imported, diags := req.Private.GetKey(ctx, importedKey)
	resp.Diagnostics.Append(diags...)
	var state, plan types.Map
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("values"), &state)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("values"), &plan)...)
	if resp.Diagnostics.HasError() || len(imported) == 0 || plan.IsUnknown() {
		return
	}
	var left []string
	for name := range state.Elements() {
		if _, managed := plan.Elements()[name]; !managed {
			left = append(left, name)
		}
	}
	if len(left) > 0 {
		slices.Sort(left)
		resp.Diagnostics.AddAttributeWarning(path.Root("values"), "Some columns of the imported row are not managed",
			fmt.Sprintf("These columns have a value in n8n but are not in values: %s. The plan shows them as removed, but they keep "+
				"their values in n8n. To empty a column, set it to null.", quoteAll(left)))
	}
}

func (r *dataTableRowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dataTableRowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tableID := plan.DataTableID.ValueString()
	values, ok := r.encodeValues(ctx, tableID, plan.Values, nil, &resp.Diagnostics)
	if !ok {
		return
	}
	created, err := r.client.InsertRow(ctx, tableID, values)
	if err != nil {
		addAPIError(&resp.Diagnostics, "creating the data table row", err)
		return
	}
	id, ok := created["id"].(json.Number)
	if !ok {
		resp.Diagnostics.AddError("Error creating the data table row", "n8n did not return the ID of the new row.")
		return
	}
	plan.ID = types.StringValue(id.String())
	plan.CreatedAt = createdAt(created)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *dataTableRowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dataTableRowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := r.find(ctx, state)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the data table row", err)
		return
	}
	table, err := r.client.GetDataTable(ctx, state.DataTableID.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading the columns of the data table", err)
		return
	}
	state.Values = reconcileValues(state.Values, table.Columns, found)
	state.CreatedAt = createdAt(found)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *dataTableRowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state dataTableRowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tableID := state.DataTableID.ValueString()
	imported, diags := req.Private.GetKey(ctx, importedKey)
	resp.Diagnostics.Append(diags...)
	managed := state.Values
	if len(imported) > 0 {
		managed = nil
	}
	values, ok := r.encodeValues(ctx, tableID, plan.Values, managed, &resp.Diagnostics)
	if !ok {
		return
	}
	if _, err := r.find(ctx, state); err != nil {
		addAPIError(&resp.Diagnostics, "finding the data table row", err)
		return
	}
	if len(values) > 0 {
		id, err := rowID(state.ID.ValueString())
		if err == nil {
			err = r.client.UpdateRow(ctx, tableID, id, values)
		}
		if err != nil {
			addAPIError(&resp.Diagnostics, "updating the data table row", err)
			return
		}
	}
	if len(imported) > 0 {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, importedKey, nil)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *dataTableRowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dataTableRowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, err := r.find(ctx, state)
	if err == nil {
		var id int64
		if id, err = rowID(state.ID.ValueString()); err == nil {
			err = r.client.DeleteRow(ctx, state.DataTableID.ValueString(), id)
		}
	}
	if err != nil && !client.IsNotFound(err) {
		addAPIError(&resp.Diagnostics, "deleting the data table row", err)
	}
}

func (r *dataTableRowResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	tableID, id, _ := strings.Cut(req.ID, "/")
	if _, err := rowID(id); err != nil || tableID == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Use data_table_id/row_id, where row_id is a number, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("data_table_id"), tableID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, importedKey, []byte("true"))...)
}

func rowID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q is not a row ID", s)
	}
	return id, nil
}

func createdAt(row map[string]any) types.String {
	s, _ := row["createdAt"].(string)
	return stringOrNull(s)
}

// find returns the row that state describes. A row with the same ID and another
// creation time is a different row, and counts as not found.
func (r *dataTableRowResource) find(ctx context.Context, state dataTableRowModel) (map[string]any, error) {
	id, err := rowID(state.ID.ValueString())
	if err != nil {
		return nil, err
	}
	found, err := r.client.GetRow(ctx, state.DataTableID.ValueString(), id)
	if err != nil {
		return nil, err
	}
	if !state.CreatedAt.IsNull() && !createdAt(found).Equal(state.CreatedAt) {
		return nil, client.RowNotFound(state.DataTableID.ValueString(), id)
	}
	return found, nil
}

// encodeValues converts values for n8n. Columns that only old names are cleared,
// unless the table no longer has them.
func (r *dataTableRowResource) encodeValues(ctx context.Context, tableID string, values, old map[string]types.String, diags *diag.Diagnostics) (map[string]any, bool) {
	table, err := r.client.GetDataTable(ctx, tableID)
	if err != nil {
		addAPIError(diags, "reading the columns of the data table", err)
		return nil, false
	}
	columnTypes := map[string]string{}
	var names []string
	for _, c := range table.Columns {
		columnTypes[c.Name] = c.Type
		names = append(names, c.Name)
	}
	out := map[string]any{}
	for name := range old {
		if _, exists := columnTypes[name]; exists {
			out[name] = nil
		}
	}
	for name, v := range values {
		at := path.Root("values").AtMapKey(name)
		typ, exists := columnTypes[name]
		if !exists {
			diags.AddAttributeError(at, "Unknown column", fmt.Sprintf("Data table %q has no column %q. Its columns are: %s.", table.Name, name, quoteAll(names)))
			continue
		}
		if v.IsNull() {
			out[name] = nil
			continue
		}
		encoded, err := encodeValue(typ, v.ValueString())
		if err != nil {
			diags.AddAttributeError(at, "Invalid value", fmt.Sprintf("Column %q: %s.", name, err))
			continue
		}
		out[name] = encoded
	}
	return out, !diags.HasError()
}
