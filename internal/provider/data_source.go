package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// All data sources do the same: they read objects and copy a few fields. So they
// are declared as data in data_sources.go, and dataSource serves every one.

type valueKind int

const (
	textValue valueKind = iota
	boolValue
	intValue
	floatValue
	textsValue
	// jsonValue is any JSON, given as text.
	jsonValue
	// textMapValue is a map of values, written as strings.
	textMapValue
	objectValue
	objectsValue
)

type dataField struct {
	name string
	kind valueKind
	doc  string
	// key is where the value is in n8n's object. Dots lead into nested objects.
	key string
	// value replaces key where the value has to be derived.
	value func(map[string]any) any
	// detail marks what n8n returns only for a single object, not in a list.
	detail bool
	fields []dataField
}

type dataArgument struct {
	name     string
	kind     valueKind
	doc      string
	required bool
	// query is the parameter that n8n knows the argument by, if any.
	query      string
	validators []validator.String
}

type dataDefinition struct {
	name      string
	doc       string
	arguments []dataArgument
	fields    []dataField
	read      func(context.Context, *client.Client, dataInput) (map[string]any, error)
}

func (f dataField) attrType() attr.Type {
	switch f.kind {
	case boolValue:
		return types.BoolType
	case intValue:
		return types.Int64Type
	case floatValue:
		return types.Float64Type
	case textsValue:
		return types.ListType{ElemType: types.StringType}
	case textMapValue:
		return types.MapType{ElemType: types.StringType}
	case objectValue:
		return f.objectType()
	case objectsValue:
		return types.ListType{ElemType: f.objectType()}
	default:
		return types.StringType
	}
}

func (f dataField) objectType() types.ObjectType {
	out := types.ObjectType{AttrTypes: map[string]attr.Type{}}
	for _, inner := range f.fields {
		out.AttrTypes[inner.name] = inner.attrType()
	}
	return out
}

func (f dataField) attribute() schema.Attribute {
	switch f.kind {
	case boolValue:
		return schema.BoolAttribute{Computed: true, MarkdownDescription: f.doc}
	case intValue:
		return schema.Int64Attribute{Computed: true, MarkdownDescription: f.doc}
	case floatValue:
		return schema.Float64Attribute{Computed: true, MarkdownDescription: f.doc}
	case textsValue:
		return schema.ListAttribute{Computed: true, MarkdownDescription: f.doc, ElementType: types.StringType}
	case textMapValue:
		return schema.MapAttribute{Computed: true, MarkdownDescription: f.doc, ElementType: types.StringType}
	case objectValue:
		return schema.SingleNestedAttribute{Computed: true, MarkdownDescription: f.doc, Attributes: attributesOf(f.fields)}
	case objectsValue:
		return schema.ListNestedAttribute{Computed: true, MarkdownDescription: f.doc,
			NestedObject: schema.NestedAttributeObject{Attributes: attributesOf(f.fields)}}
	default:
		return schema.StringAttribute{Computed: true, MarkdownDescription: f.doc}
	}
}

func attributesOf(fields []dataField) map[string]schema.Attribute {
	out := map[string]schema.Attribute{}
	for _, f := range fields {
		out[f.name] = f.attribute()
	}
	return out
}

func (a dataArgument) attribute(computed bool) schema.Attribute {
	// n8n ignores an empty filter and returns everything.
	checks := append([]validator.String{stringvalidator.LengthAtLeast(1)}, a.validators...)
	switch a.kind {
	case boolValue:
		return schema.BoolAttribute{Required: a.required, Optional: !a.required, Computed: computed, MarkdownDescription: a.doc}
	case intValue:
		return schema.Int64Attribute{Required: a.required, Optional: !a.required, Computed: computed, MarkdownDescription: a.doc,
			Validators: []validator.Int64{int64validator.AtLeast(1)}}
	case textsValue:
		return schema.SetAttribute{Required: a.required, Optional: !a.required, Computed: computed, MarkdownDescription: a.doc,
			ElementType: types.StringType, Validators: []validator.Set{setvalidator.ValueStringsAre(checks...)}}
	default:
		return schema.StringAttribute{Required: a.required, Optional: !a.required, Computed: computed, MarkdownDescription: a.doc,
			Validators: checks}
	}
}

func lookUp(item map[string]any, key string) any {
	head, rest, nested := strings.Cut(key, ".")
	if !nested {
		return item[head]
	}
	inner, _ := item[head].(map[string]any)
	return lookUp(inner, rest)
}

func (f dataField) from(item map[string]any) (attr.Value, error) {
	if f.value != nil {
		return f.convert(f.value(item))
	}
	return f.convert(lookUp(item, f.key))
}

// convert fails on an unexpected type instead of hiding it as an empty value.
func (f dataField) convert(v any) (attr.Value, error) {
	unexpected := fmt.Errorf("n8n returned an unexpected value for %s: %T", f.name, v)
	switch f.kind {
	case jsonValue:
		if v == nil {
			return types.StringNull(), nil
		}
		b, err := json.Marshal(v)
		return types.StringValue(string(b)), err
	case boolValue:
		b, ok := v.(bool)
		if v == nil {
			return types.BoolNull(), nil
		} else if !ok {
			return nil, unexpected
		}
		return types.BoolValue(b), nil
	case intValue:
		n, ok := v.(json.Number)
		if v == nil {
			return types.Int64Null(), nil
		} else if !ok {
			return nil, unexpected
		}
		i, err := n.Int64()
		return types.Int64Value(i), err
	case floatValue:
		n, ok := v.(json.Number)
		if v == nil {
			return types.Float64Null(), nil
		} else if !ok {
			return nil, unexpected
		}
		i, err := n.Float64()
		return types.Float64Value(i), err
	case textsValue:
		list, _ := v.([]any)
		out := []attr.Value{}
		for _, i := range list {
			s, ok := i.(string)
			if !ok {
				return nil, unexpected
			}
			out = append(out, types.StringValue(s))
		}
		return types.ListValueMust(types.StringType, out), nil
	case textMapValue:
		m, _ := v.(map[string]any)
		out := map[string]attr.Value{}
		for k, i := range m {
			if i == nil {
				out[k] = types.StringNull()
			} else {
				out[k] = types.StringValue(formatValue(i))
			}
		}
		return types.MapValueMust(types.StringType, out), nil
	case objectValue:
		m, ok := v.(map[string]any)
		if v == nil {
			return types.ObjectNull(f.objectType().AttrTypes), nil
		} else if !ok {
			return nil, unexpected
		}
		return f.convertObject(m)
	case objectsValue:
		list, ok := v.([]map[string]any)
		if !ok {
			return nil, unexpected
		}
		out := []attr.Value{}
		for _, i := range list {
			o, err := f.convertObject(i)
			if err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return types.ListValueMust(f.objectType(), out), nil
	default:
		switch s := v.(type) {
		case nil:
			return types.StringNull(), nil
		case string:
			return types.StringValue(s), nil
		case json.Number:
			return types.StringValue(s.String()), nil
		default:
			return nil, unexpected
		}
	}
}

func (f dataField) convertObject(m map[string]any) (attr.Value, error) {
	out := map[string]attr.Value{}
	for _, inner := range f.fields {
		v, err := inner.from(m)
		if err != nil {
			return nil, err
		}
		out[inner.name] = v
	}
	return types.ObjectValueMust(f.objectType().AttrTypes, out), nil
}

// dataInput holds the configured arguments. Those left out are missing.
type dataInput struct {
	arguments []dataArgument
	values    map[string]attr.Value
}

func (in dataInput) text(name string) string {
	s, _ := in.values[name].(types.String)
	return s.ValueString()
}

func (in dataInput) int(name string) int64 {
	i, _ := in.values[name].(types.Int64)
	return i.ValueInt64()
}

func (in dataInput) texts(name string) []string {
	set, _ := in.values[name].(types.Set)
	var out []string
	for _, v := range set.Elements() {
		s, _ := v.(types.String)
		out = append(out, s.ValueString())
	}
	return out
}

func (in dataInput) query() url.Values {
	q := url.Values{}
	for _, a := range in.arguments {
		v, ok := in.values[a.name]
		if !ok || a.query == "" {
			continue
		}
		switch v := v.(type) {
		case types.String:
			q.Set(a.query, v.ValueString())
		case types.Bool:
			q.Set(a.query, fmt.Sprint(v.ValueBool()))
		case types.Set:
			q.Set(a.query, strings.Join(in.texts(a.name), ","))
		}
	}
	return q
}

type dataSource struct {
	definition dataDefinition
	client     *client.Client
}

func (d *dataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.definition.name
}

func (d *dataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := attributesOf(d.definition.fields)
	for _, a := range d.definition.arguments {
		_, computed := attributes[a.name]
		attributes[a.name] = a.attribute(computed && !a.required)
	}
	resp.Schema = schema.Schema{MarkdownDescription: d.definition.doc, Attributes: attributes}
}

func (d *dataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureClient(req.ProviderData, &resp.Diagnostics)
}

func (d *dataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	in := dataInput{arguments: d.definition.arguments, values: map[string]attr.Value{}}
	for _, a := range in.arguments {
		var v attr.Value
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(a.name), &v)...)
		if v != nil && !v.IsNull() {
			in.values[a.name] = v
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	found, err := d.definition.read(ctx, d.client, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "reading n8n_"+d.definition.name, err)
		return
	}
	resp.State.Raw = req.Config.Raw
	d.fill(ctx, in, found, resp)
}

func (d *dataSource) fill(ctx context.Context, in dataInput, found map[string]any, resp *datasource.ReadResponse) {
	for _, f := range d.definition.fields {
		// Terraform requires a configured value to stay exactly as it is.
		if _, configured := in.values[f.name]; configured {
			continue
		}
		v, err := f.from(found)
		if err != nil {
			resp.Diagnostics = append(resp.Diagnostics, diag.NewErrorDiagnostic("Unexpected answer from n8n", err.Error()))
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(f.name), v)...)
	}
}
