package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const row = "n8n_data_table_row.r"

func rowConfig(values string) string {
	return fmt.Sprintf("resource \"n8n_data_table_row\" \"r\" {\n  data_table_id = n8n_data_table.t.id\n  values = {\n%s\n  }\n}\n", values)
}

// remoteRow asserts columns of a row in n8n, written as fmt prints them.
func remoteRow(t *testing.T, id int64, want map[string]string) resource.TestCheckFunc {
	t.Helper()
	return withTable(t, func(ctx context.Context, c *client.Client, tableID string) error {
		got, err := c.GetRow(ctx, tableID, id)
		if err != nil {
			return err
		}
		for k, v := range want {
			if s := fmt.Sprint(got[k]); s != v {
				return fmt.Errorf("column %s in n8n = %s, want %s", k, s, v)
			}
		}
		return nil
	})
}

func rowImportID(s *terraform.State) (string, error) {
	table, err := resourceID(s, dt)
	if err != nil {
		return "", err
	}
	id, err := resourceID(s, row)
	return table + "/" + id, err
}

func TestAccDataTableRow_basic(t *testing.T) {
	table := tableConfig(randName(), "", "text:string", "amount:number", "done:boolean", "due:date")
	first := table + rowConfig(`text = "a", amount = 1.5, done = true, due = "2026-01-02T00:00:00.000Z"`)
	second := table + rowConfig(`text = "b", amount = 1.5, done = null`)
	empty := table + rowConfig("")
	sameID := statecheck.CompareValue(compare.ValuesSame())
	tableTest(t,
		resource.TestStep{
			Config:            first,
			ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(row, tfjsonpath.New("id"))},
			Check:             remoteRow(t, 1, map[string]string{"text": "a", "amount": "1.5", "done": "true", "due": "2026-01-02T00:00:00.000Z"}),
		},
		resource.TestStep{Config: first, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{ResourceName: row, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: rowImportID},
		resource.TestStep{
			Config:            second,
			ConfigStateChecks: []statecheck.StateCheck{sameID.AddStateValue(row, tfjsonpath.New("id"))},
			Check:             remoteRow(t, 1, map[string]string{"text": "b", "amount": "1.5", "done": "<nil>", "due": "<nil>"}),
		},
		resource.TestStep{Config: second, ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: empty, Check: remoteRow(t, 1, map[string]string{"text": "<nil>", "amount": "<nil>"})},
		resource.TestStep{Config: empty, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccDataTableRow_emptySecondPlan(t *testing.T) {
	cfg := tableConfig(randName(), "", "s:string", "s2:string", "n:number", "big:number", "d:date", "d2:date", "nothing:string") +
		rowConfig(`s = "TRUE", s2 = "", n = "1.50", big = "9007199254740993", d = "2026-01-02", d2 = "2026-01-02T02:00:00+02:00", nothing = null`)
	tableTest(t,
		resource.TestStep{
			Config: cfg,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(row, tfjsonpath.New("values").AtMapKey("n"), knownvalue.StringExact("1.50")),
			},
			Check: remoteRow(t, 1, map[string]string{
				"s": "TRUE", "s2": "", "n": "1.5", "big": "9007199254740992",
				"d": "2026-01-02T00:00:00.000Z", "d2": "2026-01-02T00:00:00.000Z", "nothing": "<nil>",
			}),
		},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccDataTableRow_drift(t *testing.T) {
	cfg := tableConfig(randName(), "", "a:string") + rowConfig(`a = "mine"`)
	tableTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				return c.UpdateRow(ctx, id, 1, map[string]any{"a": "theirs"})
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg, Check: remoteRow(t, 1, map[string]string{"a": "mine"})},
	)
}

func TestAccDataTableRow_ignoresOtherColumns(t *testing.T) {
	table := tableConfig(randName(), "", "a:string", "other:string")
	tableTest(t,
		resource.TestStep{
			Config: table + rowConfig(`a = "x"`),
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				return c.UpdateRow(ctx, id, 1, map[string]any{"other": "theirs"})
			}),
		},
		resource.TestStep{Config: table + rowConfig(`a = "x"`), ConfigPlanChecks: emptyPlan()},
		resource.TestStep{Config: table + rowConfig(`a = "y"`), Check: remoteRow(t, 1, map[string]string{"a": "y", "other": "theirs"})},
	)
}

func TestAccDataTableRow_invalidValues(t *testing.T) {
	table := tableConfig(randName(), "", "a:string", "done:boolean")
	tableTest(t,
		resource.TestStep{Config: table + rowConfig(`a = "x", nope = "y"`), ExpectError: regexp.MustCompile(`no\s+column\s+"nope"`)},
		resource.TestStep{Config: table + rowConfig(`a = "x", nope = null`), ExpectError: regexp.MustCompile(`no\s+column\s+"nope"`)},
		resource.TestStep{Config: table + rowConfig(`done = "yes"`), ExpectError: regexp.MustCompile(`true\s+or\s+false`)},
	)
}

// The table is updated first, so the row must not try to clear a column that
// is gone by then.
func TestAccDataTableRow_columnRemovedToo(t *testing.T) {
	name := randName()
	after := tableConfig(name, "", "a:string") + rowConfig(`a = "x"`)
	tableTest(t,
		resource.TestStep{Config: tableConfig(name, "", "a:string", "b:string") + rowConfig(`a = "x", b = "y"`)},
		resource.TestStep{Config: after, Check: remoteRow(t, 1, map[string]string{"a": "x"})},
		resource.TestStep{Config: after, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccDataTableRow_disappears(t *testing.T) {
	cfg := tableConfig(randName(), "", "a:string") + rowConfig(`a = "x"`)
	tableTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				return c.DeleteRow(ctx, id, 1)
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{Config: cfg},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

// On SQLite, n8n gives the ID of a deleted last row to the next one. Terraform
// must not take that row for its own. PostgreSQL never reuses an ID.
func TestAccDataTableRow_reusedIDIsAnotherRow(t *testing.T) {
	table := tableConfig(randName(), "", "a:string")
	var theirs int64
	checkTheirs := func(s *terraform.State) error {
		return remoteRow(t, theirs, map[string]string{"a": "theirs"})(s)
	}
	cfg := table + rowConfig(`a = "mine"`)
	tableTest(t,
		resource.TestStep{
			Config: cfg,
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				if err := c.DeleteRow(ctx, id, 1); err != nil {
					return err
				}
				inserted, err := c.InsertRow(ctx, id, map[string]any{"a": "theirs"})
				if err != nil {
					return err
				}
				theirs, err = strconv.ParseInt(fmt.Sprint(inserted["id"]), 10, 64)
				return err
			}),
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config: cfg,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(row, plancheck.ResourceActionCreate)},
			},
			Check: resource.ComposeAggregateTestCheckFunc(
				checkTheirs,
				func(s *terraform.State) error {
					id, err := resourceID(s, row)
					if err != nil {
						return err
					}
					mine, err := strconv.ParseInt(id, 10, 64)
					if err != nil {
						return err
					}
					return remoteRow(t, mine, map[string]string{"a": "mine"})(s)
				},
			),
		},
		resource.TestStep{Config: table, Check: checkTheirs},
	)
}

func TestAccDataTableRow_tableChangeReplaces(t *testing.T) {
	tables := tableConfig(randName(), "", "a:string") + fmt.Sprintf(`
resource "n8n_data_table" "u" {
  name    = %q
  columns = [{ name = "a", type = "string" }]
}
`, randName())
	const moved = `
resource "n8n_data_table_row" "r" {
  data_table_id = n8n_data_table.u.id
  values        = { a = "x" }
}
`
	tableTest(t,
		resource.TestStep{Config: tables + rowConfig(`a = "x"`)},
		resource.TestStep{
			Config: tables + moved,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(row, plancheck.ResourceActionDestroyBeforeCreate)},
			},
			Check: withTable(t, func(ctx context.Context, c *client.Client, id string) error {
				_, err := c.GetRow(ctx, id, 1)
				if err == nil {
					return errors.New("the row is still in the old table")
				}
				if client.IsNotFound(err) {
					return nil
				}
				return err
			}),
		},
	)
}

func TestAccDataTableRow_badImportID(t *testing.T) {
	cfg := tableConfig(randName(), "", "a:string") + rowConfig(`a = "x"`)
	bad := func(id string) resource.TestStep {
		return resource.TestStep{Config: cfg, ResourceName: row, ImportState: true, ImportStateId: id, ExpectError: regexp.MustCompile(`data_table_id/row_id`)}
	}
	tableTest(t, resource.TestStep{Config: cfg}, bad("1"), bad("abc/"), bad("/1"), bad("abc/x"), bad("abc/0"))
}
