package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// Tests that Terraform leaves alone what it did not create and does not manage.

// fakeServer answers by "METHOD path" and records what was called.
func fakeServer(t *testing.T, answers map[string]string) (*client.Client, func() string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		call := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1")
		mu.Lock()
		line := call
		if r.URL.RawQuery != "" {
			line += "?" + r.URL.RawQuery
		}
		calls = append(calls, line+" "+string(b))
		mu.Unlock()
		body, ok := answers[call]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"unexpected call"}`
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(calls, "\n")
	}
}

func TestAccDataTableRow_importKeepsUnmanagedColumns(t *testing.T) {
	table := tableConfig(randName(), "", "a:string", "other:string", "n:number")
	importBlock := func(id string) string {
		return "import {\n  to = n8n_data_table_row.r\n  id = \"${n8n_data_table.t.id}/" + id + "\"\n}\n"
	}
	tableTest(t,
		resource.TestStep{
			Config: table,
			Check: withTable(t, func(ctx context.Context, c *client.Client, tableID string) error {
				_, err := c.InsertRow(ctx, tableID, map[string]any{"a": "x", "other": "from a workflow", "n": 5})
				return err
			}),
		},
		resource.TestStep{
			Config: table + importBlock("1") + rowConfig(`a = "y"`),
			Check:  remoteRow(t, 1, map[string]string{"a": "y", "other": "from a workflow", "n": "5"}),
		},
		resource.TestStep{Config: table + rowConfig(`a = "y"`), ConfigPlanChecks: emptyPlan()},
		// From here on the row behaves like one that Terraform created.
		resource.TestStep{
			Config: table + rowConfig(`a = "y", n = 6`),
			Check:  remoteRow(t, 1, map[string]string{"n": "6", "other": "from a workflow"}),
		},
		resource.TestStep{
			Config: table + rowConfig(`a = "y"`),
			Check:  remoteRow(t, 1, map[string]string{"n": "<nil>", "other": "from a workflow"}),
		},
	)
}

// SQLite gives the ID of a deleted last row to the next one, possibly between
// plan and apply.
func TestDataTableRow_leavesAnotherRowWithTheSameIDAlone(t *testing.T) {
	c, calls := fakeServer(t, map[string]string{
		"GET /data-tables/T":                `{"id":"T","name":"n","columns":[{"id":"C","name":"a","type":"string","index":0}]}`,
		"GET /data-tables/T/rows":           `{"data":[{"id":1,"createdAt":"2026-02-02T00:00:00.000Z","a":"theirs"}],"nextCursor":null}`,
		"PATCH /data-tables/T/rows/update":  `[{"id":1}]`,
		"DELETE /data-tables/T/rows/delete": `[{"id":1}]`,
	})
	ctx := context.Background()
	r := &dataTableRowResource{client: c}
	model := func(value string) dataTableRowModel {
		return dataTableRowModel{
			ID: types.StringValue("1"), DataTableID: types.StringValue("T"),
			Values:    map[string]types.String{"a": types.StringValue(value)},
			CreatedAt: types.StringValue("2026-01-01T00:00:00.000Z"),
		}
	}
	state, plan := tfsdk.State{Schema: schemaOf(r)}, tfsdk.Plan{Schema: schemaOf(r)}
	if diags := append(state.Set(ctx, model("mine")), plan.Set(ctx, model("new"))...); diags.HasError() {
		t.Fatal(diags)
	}
	updated := fwresource.UpdateResponse{State: state}
	r.Update(ctx, fwresource.UpdateRequest{State: state, Plan: plan}, &updated)
	if !updated.Diagnostics.HasError() {
		t.Error("the update of a row that is gone reported success")
	}
	deleted := fwresource.DeleteResponse{State: state}
	r.Delete(ctx, fwresource.DeleteRequest{State: state}, &deleted)
	if deleted.Diagnostics.HasError() {
		t.Errorf("deleting a row that is gone: %v", deleted.Diagnostics)
	}
	if got := calls(); strings.Contains(got, "PATCH") || strings.Contains(got, "DELETE") {
		t.Errorf("another row was changed:\n%s", got)
	}
}

// n8n itself refuses only packages that it could load.
func TestCommunityPackage_refusesInstalledPackageThatIsNotLoaded(t *testing.T) {
	c, calls := fakeServer(t, map[string]string{
		"GET /community-packages":  `[{"packageName":"n8n-nodes-a","installedVersion":"1.0.0","failedLoading":true}]`,
		"POST /community-packages": `{}`,
	})
	ctx := context.Background()
	r := &communityPackageResource{client: c}
	plan := tfsdk.Plan{Schema: schemaOf(r)}
	if diags := plan.Set(ctx, communityPackageModel{types.StringValue("n8n-nodes-a"), types.StringValue("2.0.0")}); diags.HasError() {
		t.Fatal(diags)
	}
	resp := fwresource.CreateResponse{State: tfsdk.State{Schema: schemaOf(r)}}
	r.Create(ctx, fwresource.CreateRequest{Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "terraform import") {
		t.Errorf("diagnostics = %v, want an error that suggests an import", resp.Diagnostics)
	}
	if strings.Contains(calls(), "POST") {
		t.Error("the package was installed over the existing one")
	}
}

func TestDataTable_isCreatedInTheConfiguredProject(t *testing.T) {
	c, calls := fakeServer(t, map[string]string{"POST /data-tables": `{"id":"T","name":"n","projectId":"P","columns":[]}`})
	ctx := context.Background()
	r := &dataTableResource{client: c}
	plan := tfsdk.Plan{Schema: schemaOf(r)}
	if diags := plan.Set(ctx, dataTableModel{Name: types.StringValue("n"), ProjectID: types.StringValue("P"), ID: types.StringUnknown()}); diags.HasError() {
		t.Fatal(diags)
	}
	resp := fwresource.CreateResponse{State: tfsdk.State{Schema: schemaOf(r)}}
	r.Create(ctx, fwresource.CreateRequest{Plan: plan}, &resp)
	if !strings.Contains(calls(), `"projectId":"P"`) {
		t.Errorf("the project is not in the request: %s\n%v", calls(), resp.Diagnostics)
	}
}

// n8n trims the description of a credential. A heredoc always ends in a newline.
func TestAccCredential_paddedDescription(t *testing.T) {
	name := randName()
	padded := credentialConfig(name, "s", 1, "description = <<-EOT\n    two\n    lines\n  EOT\n")
	credentialTest(t,
		resource.TestStep{Config: padded},
		resource.TestStep{Config: padded, ConfigPlanChecks: emptyPlan()},
	)
}
