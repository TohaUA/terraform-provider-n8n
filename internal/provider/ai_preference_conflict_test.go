package provider

import (
	"context"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// n8n's API has no version check, so the provider has to compare.
func TestAIPreference_changedAfterPlanIsNotOverwritten(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		remote    string
		overwrite bool
	}{
		"unchanged":    {`{"id":"P1","content":"old","scope":"instance"}`, true},
		"new text":     {`{"id":"P1","content":"edited in n8n","scope":"instance"}`, false},
		"moved":        {`{"id":"P1","content":"old","scope":"project","projectId":"X"}`, false},
		"already done": {`{"id":"P1","content":"new","scope":"instance"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			c, calls := fakeServer(t, map[string]string{"GET /ai-preferences/P1": tc.remote, "PUT /ai-preferences/P1": tc.remote})
			r := &aiPreferenceResource{client: c}
			model := func(content string) tfsdk.State {
				return tfsdk.State(configOnly(t, r, aiPreferenceModel{
					ID: types.StringValue("P1"), Content: types.StringValue(content), Scope: types.StringValue(scopeInstance),
				}))
			}
			resp := fwresource.UpdateResponse{State: model("old")}
			r.Update(ctx, fwresource.UpdateRequest{Plan: tfsdk.Plan(model("new")), State: model("old")}, &resp)
			if sent := strings.Contains(calls(), "PUT "); sent != tc.overwrite || resp.Diagnostics.HasError() == tc.overwrite {
				t.Errorf("overwritten = %v, want %v; diagnostics = %v", sent, tc.overwrite, resp.Diagnostics)
			}
		})
	}
}
