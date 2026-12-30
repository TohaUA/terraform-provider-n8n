package provider

import (
	"encoding/json"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// Shared by the resources for settings that exist once per instance.

const settingsID = "settings"

func settingsIDAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: "Always `settings`, because an instance has these settings once.",
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

// settingField ties a field of the API to an attribute and to its place in a
// model: a *types.Bool, *types.Int64, *types.Float64 or *types.String.
type settingField struct {
	field     string
	attribute string
	value     any
}

func (f settingField) get() attr.Value {
	switch v := f.value.(type) {
	case *types.Bool:
		return *v
	case *types.Int64:
		return *v
	case *types.Float64:
		return *v
	case *types.String:
		return *v
	}
	return nil
}

func isConfigured(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }

// overlaySettings puts the configured values over the current ones. All others
// stay as n8n has them now, even if the state still holds an older value.
func overlaySettings(s client.Settings, configured []settingField) {
	for _, f := range configured {
		if !isConfigured(f.get()) {
			continue
		}
		switch v := f.value.(type) {
		case *types.Bool:
			s[f.field] = v.ValueBool()
		case *types.Int64:
			s[f.field] = json.Number(strconv.FormatInt(v.ValueInt64(), 10))
		case *types.Float64:
			s[f.field] = json.Number(strconv.FormatFloat(v.ValueFloat64(), 'g', -1, 64))
		case *types.String:
			s[f.field] = v.ValueString()
		}
	}
}

// fillFromSettings copies the values of n8n into the fields that match. A field
// that this version of n8n does not have becomes null.
func fillFromSettings(fields []settingField, s client.Settings, match func(attr.Value) bool) {
	for _, f := range fields {
		if !match(f.get()) {
			continue
		}
		switch v := f.value.(type) {
		case *types.Bool:
			*v = types.BoolNull()
			if b, ok := s[f.field].(bool); ok {
				*v = types.BoolValue(b)
			}
		case *types.Int64:
			*v = types.Int64Null()
			if n, ok := s[f.field].(json.Number); ok {
				if i, err := n.Int64(); err == nil {
					*v = types.Int64Value(i)
				}
			}
		case *types.Float64:
			*v = types.Float64Null()
			if n, ok := s[f.field].(json.Number); ok {
				if x, err := n.Float64(); err == nil {
					*v = types.Float64Value(x)
				}
			}
		case *types.String:
			*v = types.StringNull()
			if text, ok := s[f.field].(string); ok {
				*v = types.StringValue(text)
			}
		}
	}
}

func anyValue(attr.Value) bool { return true }

func warnSettingsStay(diags *diag.Diagnostics, what string) {
	diags.AddWarning("The "+what+" settings stay as they are",
		"n8n always has these settings, so destroying this resource only makes Terraform forget them. "+
			"To go back to other values, apply them before you remove the resource.")
}

// addSettingsError explains the conflict that n8n answers when an environment
// variable of the server fixes a value.
func addSettingsError(diags *diag.Diagnostics, action string, err error) {
	if client.IsConflict(err) {
		diags.AddError("Error "+action, err.Error()+"\n\nEnvironment variables of the n8n server win over the API. "+
			"Keep the values that n8n has now, leave these settings out of the configuration, or change the environment variables.")
		return
	}
	addAPIError(diags, action, err)
}
