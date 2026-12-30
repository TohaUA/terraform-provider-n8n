package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const dt = "n8n_data_table.t"

// tableConfig takes columns as "name:type".
func tableConfig(name, extra string, columns ...string) string {
	var b strings.Builder
	for _, c := range columns {
		n, typ, _ := strings.Cut(c, ":")
		fmt.Fprintf(&b, "    { name = %q, type = %q },\n", n, typ)
	}
	return fmt.Sprintf("resource \"n8n_data_table\" \"t\" {\n  name = %q\n  columns = [\n%s  ]\n  %s\n}\n", name, b.String(), extra)
}

func tableTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy: checkDestroyed("n8n_data_table", func(ctx context.Context, rs *terraform.InstanceState) error {
			_, err := testAccClient(t).GetDataTable(ctx, rs.ID)
			return err
		}),
		Steps: steps,
	})
}

func withTable(t *testing.T, f func(ctx context.Context, c *client.Client, tableID string) error) resource.TestCheckFunc {
	t.Helper()
	return func(s *terraform.State) error {
		id, err := resourceID(s, dt)
		if err != nil {
			return err
		}
		return f(context.Background(), testAccClient(t), id)
	}
}

// remoteColumns asserts the columns in n8n, in order, as "name:type name:type".
func remoteColumns(t *testing.T, want string) resource.TestCheckFunc {
	t.Helper()
	return withTable(t, func(ctx context.Context, c *client.Client, id string) error {
		found, err := c.GetDataTable(ctx, id)
		if err != nil {
			return err
		}
		var got []string
		for _, col := range found.Columns {
			got = append(got, col.Name+":"+col.Type)
		}
		if s := strings.Join(got, " "); s != want {
			return fmt.Errorf("columns in n8n = %q, want %q", s, want)
		}
		return nil
	})
}

func TestAccDataTable_basic(t *testing.T) {
	first, second := randName(), randName()
	columns := []string{"text:string", "amount:number", "done:boolean", "due:date"}
	sameID := statecheck.CompareValue(compare.ValuesSame())
	tableTest(t,
		resource.TestStep{
			Config: tableConfig(first, "", columns...),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(dt, tfjsonpath.New("name"), knownvalue.StringExact(first)),
				statecheck.ExpectKnownValue(dt, tfjsonpath.New("project_id"), knownvalue.StringRegexp(regexp.MustCompile(`^[A-Za-z0-9]{16}$`))),
				sameID.AddStateValue(dt, tfjsonpath.New("id")),
			},
			Check: remoteColumns(t, "text:string amount:number done:boolean due:date"),
		},
		resource.TestStep{Config: tableConfig(first, "", columns...), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{
			Config: tableConfig(second, "", columns...),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(dt, tfjsonpath.New("name"), knownvalue.StringExact(second)),
				sameID.AddStateValue(dt, tfjsonpath.New("id")),
			},
		},
		resource.TestStep{ResourceName: dt, ImportState: true, ImportStateVerify: true},
		resource.TestStep{Config: tableConfig(second, ""), Check: remoteColumns(t, "")},
		resource.TestStep{Config: tableConfig(second, ""), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: dt, ImportState: true, ImportStateVerify: true},
	)
}

func TestAccDataTable_columnsKeepData(t *testing.T) {
	name := randName()
	after := tableConfig(name, "", "c:string", "x:date", "a:string")
	tableTest(t,
		resource.TestStep{
			Config: tableConfig(name, "", "a:string", "b:string", "c:string"),
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				_, err := c.InsertRow(ctx, id, map[string]any{"a": "one", "b": "two", "c": "three"})
				return err
			}),
		},
		resource.TestStep{
			Config: after,
			Check: resource.ComposeAggregateTestCheckFunc(
				remoteColumns(t, "c:string x:date a:string"),
				withTable(t, func(ctx context.Context, c *client.Client, id string) error {
					row, err := c.GetRow(ctx, id, 1)
					if err != nil {
						return err
					}
					if row["a"] != "one" || row["c"] != "three" || row["x"] != nil {
						return fmt.Errorf("row = %v, want a = one, c = three and an empty x", row)
					}
					return nil
				}),
			),
		},
		resource.TestStep{Config: after, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccDataTable_columnDrift(t *testing.T) {
	cfg := tableConfig(randName(), "", "a:string", "b:number")
	tableTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				return c.AddColumn(ctx, id, "extra", "string", 0)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg, Check: remoteColumns(t, "a:string b:number")},
	)
}

func TestAccDataTable_projectChangeIsAnError(t *testing.T) {
	name := randName()
	tableTest(t,
		resource.TestStep{Config: tableConfig(name, "", "a:string")},
		resource.TestStep{
			Config:      tableConfig(name, `project_id = "OTHER"`, "a:string"),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`cannot\s+move`),
		},
	)
}

func TestAccDataTable_invalidColumns(t *testing.T) {
	invalid := func(want string, columns ...string) resource.TestStep {
		return resource.TestStep{
			Config:      tableConfig("tfacc-never", "", columns...),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(want),
		}
	}
	tableTest(t,
		invalid(`"a"\s+is\s+used\s+twice`, "a:string", "a:number"),
		invalid(`"A"\s+is\s+used\s+twice`, "a:string", "A:string"),
		invalid(`reserved`, "id:number"),
		invalid(`reserved`, "createdAt:date"),
		invalid(`reserved`, "UpdatedAt:date"),
		invalid(`must\s+start\s+with\s+a\s+letter`, "1abc:string"),
		invalid(`value\s+must\s+be\s+one\s+of`, "a:text"),
	)
}

// n8n trims Unicode spaces too.
func TestAccDataTable_untrimmedName(t *testing.T) {
	var steps []resource.TestStep
	for _, name := range []string{" tfacc-never", "tfacc-never\n", "tfacc-never\u00a0", "\ufefftfacc-never"} {
		steps = append(steps, resource.TestStep{
			Config:      tableConfig(name, "", "a:string"),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`start\s+or\s+end\s+with\s+a\s+space`),
		})
	}
	tableTest(t, steps...)
}

func TestAccDataTable_disappears(t *testing.T) {
	cfg := tableConfig(randName(), "", "a:string")
	tableTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				return c.DeleteDataTable(ctx, id)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

// A column that appears between plan and apply was in no warning, so its data
// must survive the apply.
func TestAccDataTable_keepsUnplannedColumn(t *testing.T) {
	name := randName()
	var tableID string
	armed := false
	provider := interceptingProxy(t, func(_ http.ResponseWriter, r *http.Request) bool {
		if armed && r.Method == http.MethodPatch {
			armed = false
			if err := testAccClient(t).AddColumn(context.Background(), tableID, "surprise", "string", 0); err != nil {
				t.Error(err)
			}
		}
		return false
	})
	tableTest(t,
		resource.TestStep{
			Config: provider + tableConfig(name, "", "a:string"),
			Check: withTable(t, func(_ context.Context, _ *client.Client, id string) error {
				tableID, armed = id, true
				return nil
			}),
		},
		resource.TestStep{
			Config:      provider + tableConfig(name+"-2", "", "a:string", "b:string"),
			ExpectError: regexp.MustCompile(`surprise`),
		},
		resource.TestStep{
			RefreshState:       true,
			Check:              remoteColumns(t, "surprise:string a:string"),
			ExpectNonEmptyPlan: true,
		},
	)
}

func TestDataTable_WarnsBeforeLosingData(t *testing.T) {
	ctx := context.Background()
	r := &dataTableResource{}
	s := schemaOf(r)

	planned := func(columns any) fwresource.ModifyPlanResponse {
		t.Helper()
		state := tfsdk.State{Schema: s}
		diags := state.Set(ctx, dataTableModel{
			ID: types.StringValue("T"), Name: types.StringValue("n"), ProjectID: types.StringValue("P"),
			Columns: []column{{"a", "string"}, {"b", "string"}},
		})
		plan := tfsdk.Plan{Schema: s, Raw: state.Raw.Copy()}
		diags.Append(plan.SetAttribute(ctx, columnsPath, columns)...)
		if diags.HasError() {
			t.Fatal(diags)
		}
		resp := fwresource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, fwresource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
		return resp
	}

	if d := planned([]column{{"b", "string"}, {"x", "date"}, {"a", "string"}}).Diagnostics; len(d) != 0 {
		t.Errorf("nothing is lost, got %v", d)
	}
	d := planned([]column{{"a", "string"}, {"b2", "string"}}).Diagnostics
	if d.WarningsCount() != 1 || d.HasError() || !strings.Contains(d[0].Detail(), `"b"`) {
		t.Errorf("renaming b: got %v, want one warning that names it", d)
	}
	d = planned(types.ListUnknown(columnObjectType)).Diagnostics
	if d.WarningsCount() != 1 || d.HasError() {
		t.Errorf("unknown columns: got %v, want one warning", d)
	}
}
