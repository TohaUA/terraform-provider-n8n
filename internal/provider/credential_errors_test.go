package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestCredential_invalidDataHidesTheSourceLine(t *testing.T) {
	ctx := context.Background()
	const broken = `{"password": "hush-hush"`
	check := func(t *testing.T, diags diag.Diagnostics) {
		t.Helper()
		if !diags.HasError() || showsSourceLine(diags, "data_wo") {
			t.Fatalf("diagnostics = %v, want an error without a source line", diags)
		}
		if text := diags[0].Summary() + diags[0].Detail(); !strings.Contains(text, "data_wo") || strings.Contains(text, "hush-hush") {
			t.Errorf("error = %s", text)
		}
	}
	r := &credentialResource{}
	model := func(version int64) credentialModel {
		return credentialModel{ID: types.StringValue("C"), Name: types.StringValue("n"), Type: types.StringValue("t"), DataWOVersion: types.Int64Value(version)}
	}
	config := model(2)
	config.DataWO = types.StringValue(broken)
	t.Run("validation", func(t *testing.T) {
		var resp validator.StringResponse
		jsonObjectValidator{}.ValidateString(ctx, validator.StringRequest{Path: path.Root("data_wo"), ConfigValue: types.StringValue(broken)}, &resp)
		check(t, resp.Diagnostics)
	})
	t.Run("create", func(t *testing.T) {
		var resp fwresource.CreateResponse
		r.Create(ctx, fwresource.CreateRequest{Config: configOnly(t, r, config), Plan: tfsdk.Plan(configOnly(t, r, model(2)))}, &resp)
		check(t, resp.Diagnostics)
	})
	t.Run("update", func(t *testing.T) {
		var resp fwresource.UpdateResponse
		r.Update(ctx, fwresource.UpdateRequest{
			Config: configOnly(t, r, config), Plan: tfsdk.Plan(configOnly(t, r, model(2))), State: tfsdk.State(configOnly(t, r, model(1))),
		}, &resp)
		check(t, resp.Diagnostics)
	})
}
