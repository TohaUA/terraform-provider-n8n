package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

func dataTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccFactories,
		CheckDestroy:             everythingGone(t),
		Steps:                    steps,
	})
}

// outputs turns output names and expected values into one check.
func outputs(want map[string]string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for name, value := range want {
			got, ok := s.RootModule().Outputs[name]
			if !ok || fmt.Sprint(got.Value) != value {
				return fmt.Errorf("output %s = %v, want %s", name, got, value)
			}
		}
		return nil
	}
}

func output(name, expression string) string {
	return fmt.Sprintf("output %q {\n  value = %s\n}\n", name, expression)
}

func TestAccData_workflowsAndTags(t *testing.T) {
	name := randName()
	cfg := fmt.Sprintf(`
resource "n8n_tag" "t" {
  name = %[1]q
}
resource "n8n_workflow" "w" {
  name        = %[1]q
  description = "about"
  definition  = jsonencode({ nodes = [], connections = {} })
  tag_ids     = [n8n_tag.t.id]
}
# n8n finds parts of a name, and that must not count as a match.
resource "n8n_workflow" "longer" {
  name       = "%[1]s-longer"
  definition = jsonencode({ nodes = [], connections = {} })
}
data "n8n_tag" "name" {
  name = n8n_tag.t.name
}
data "n8n_tag" "id" {
  id = n8n_tag.t.id
}
data "n8n_tags" "all" {
  depends_on = [n8n_tag.t]
}
data "n8n_workflow" "name" {
  name       = %[1]q
  depends_on = [n8n_workflow.w, n8n_workflow.longer]
}
data "n8n_workflow" "id" {
  id = n8n_workflow.w.id
}
data "n8n_workflows" "tagged" {
  tags       = [n8n_tag.t.name]
  published  = false
  project_id = n8n_workflow.w.project_id
  depends_on = [n8n_workflow.w, n8n_workflow.longer]
}
data "n8n_workflows" "none" {
  tags       = [n8n_tag.t.name]
  published  = true
  depends_on = [n8n_workflow.w]
}
`, name) +
		output("tag_by_name", "data.n8n_tag.name.id == n8n_tag.t.id") +
		output("tag_by_id", "data.n8n_tag.id.name") +
		output("tag_listed", "contains(data.n8n_tags.all.tags[*].id, n8n_tag.t.id)") +
		output("by_name", "data.n8n_workflow.name.id == n8n_workflow.w.id") +
		output("project", "data.n8n_workflow.name.project_id == n8n_workflow.w.project_id") +
		output("tags", "join(\",\", data.n8n_workflow.id.tags)") +
		output("description", "data.n8n_workflow.id.description") +
		output("tagged", "join(\",\", data.n8n_workflows.tagged.workflows[*].name)") +
		output("none", "length(data.n8n_workflows.none.workflows)")
	dataTest(t,
		resource.TestStep{Config: cfg, Check: outputs(map[string]string{
			"tag_by_name": "true", "tag_by_id": name, "tag_listed": "true", "by_name": "true", "project": "true",
			"tags": name, "description": "about", "tagged": name, "none": "0",
		})},
		resource.TestStep{Config: cfg, ConfigPlanChecks: emptyPlan()},
	)
}

func TestAccData_credentials(t *testing.T) {
	name := randName()
	cfg := credentialConfig(name, "pw", 1, `description = "about"`) + fmt.Sprintf(`
data "n8n_credential" "name" {
  name       = %q
  depends_on = [n8n_credential.c]
}
data "n8n_credentials" "all" {
  depends_on = [n8n_credential.c]
}
data "n8n_credential_schema" "basic" {
  type = "httpBasicAuth"
}
`, name) +
		output("id", "data.n8n_credential.name.id == n8n_credential.c.id") +
		output("type", "data.n8n_credential.name.type") +
		output("description", "data.n8n_credential.name.description") +
		output("project", "one([for c in data.n8n_credentials.all.credentials : c.project_id if c.name == n8n_credential.c.name]) == n8n_credential.c.project_id") +
		output("schema", "jsondecode(data.n8n_credential_schema.basic.schema).properties.user.type")
	dataTest(t,
		resource.TestStep{Config: cfg, Check: outputs(map[string]string{
			"id": "true", "type": "httpBasicAuth", "description": "about", "project": "true", "schema": "string",
		})},
		resource.TestStep{Config: `data "n8n_credential_schema" "none" { type = "nope" }`, ExpectError: regexp.MustCompile(`(?i)not\s+found`)},
	)
}

func TestAccData_dataTables(t *testing.T) {
	name := strings.ReplaceAll(randName(), "-", "_")
	cfg := fmt.Sprintf(`
resource "n8n_data_table" "t" {
  name    = %[1]q
  columns = [{ name = "z", type = "string" }, { name = "n", type = "number" }, { name = "b", type = "boolean" }]
}
resource "n8n_data_table_row" "one" {
  data_table_id = n8n_data_table.t.id
  values        = { z = "x", n = "1.5", b = "true" }
}
resource "n8n_data_table_row" "two" {
  data_table_id = n8n_data_table.t.id
  values        = { z = "y" }
  depends_on    = [n8n_data_table_row.one]
}
data "n8n_data_table" "name" {
  name       = %[1]q
  depends_on = [n8n_data_table.t]
}
data "n8n_data_tables" "all" {
  depends_on = [n8n_data_table.t]
}
data "n8n_data_table_rows" "all" {
  data_table_id = n8n_data_table.t.id
  depends_on    = [n8n_data_table_row.two]
}
data "n8n_data_table_rows" "limited" {
  data_table_id = n8n_data_table.t.id
  limit         = 1
  depends_on    = [n8n_data_table_row.two]
}
data "n8n_data_table_rows" "filtered" {
  data_table_id = n8n_data_table.t.id
  filter        = jsonencode({ type = "and", filters = [{ columnName = "z", condition = "eq", value = "y" }] })
  depends_on    = [n8n_data_table_row.two]
}
`, name) +
		output("columns", `join(",", [for c in data.n8n_data_table.name.columns : "${c.name}:${c.type}"])`) +
		output("listed", "contains(data.n8n_data_tables.all.data_tables[*].id, n8n_data_table.t.id)") +
		output("first", `join(",", [for k in ["z", "n", "b"] : data.n8n_data_table_rows.all.rows[0].values[k]])`) +
		output("null", "data.n8n_data_table_rows.all.rows[1].values.n == null") +
		output("counts", `"${length(data.n8n_data_table_rows.all.rows)} ${length(data.n8n_data_table_rows.limited.rows)}"`) +
		output("filtered", `join(",", [for r in data.n8n_data_table_rows.filtered.rows : r.values.z])`)
	dataTest(t, resource.TestStep{Config: cfg, Check: outputs(map[string]string{
		"columns": "z:string,n:number,b:boolean", "listed": "true", "first": "x,1.5,true", "null": "true", "counts": "2 1", "filtered": "y",
	})})
}

func TestAccData_agentsAndSkills(t *testing.T) {
	name := randName()
	cfg := skillConfig(name, `"do it"`, instanceWide) +
		agentConfig(name, draftAgent+"skills = [{ type = \"skill\", id = n8n_skill.s.id }]", "") + fmt.Sprintf(`
data "n8n_agent" "name" {
  name       = %[1]q
  depends_on = [n8n_agent.a]
}
data "n8n_agents" "all" {
  depends_on = [n8n_agent.a]
}
data "n8n_skill" "name" {
  name       = %[1]q
  depends_on = [n8n_skill.s]
}
data "n8n_skills" "all" {
  depends_on = [n8n_skill.s]
}
`, name) +
		output("agent", `"${data.n8n_agent.name.id == n8n_agent.a.id} ${data.n8n_agent.name.published} ${jsondecode(data.n8n_agent.name.config).instructions}"`) +
		output("skill", `"${data.n8n_skill.name.id == n8n_skill.s.id} ${data.n8n_skill.name.scope} ${data.n8n_skill.name.instructions}"`) +
		output("listed", "contains(data.n8n_agents.all.agents[*].name, n8n_agent.a.name) && contains(data.n8n_skills.all.skills[*].name, n8n_skill.s.name)")
	dataTest(t, resource.TestStep{Config: cfg, Check: outputs(map[string]string{
		"agent": "true false hi", "skill": "true instance do it", "listed": "true",
	})})
}

func TestAccData_instance(t *testing.T) {
	cfg := `
data "n8n_users" "all" {}
data "n8n_user" "owner" {
  email = one([for u in data.n8n_users.all.users : u.email if u.role == "global:owner"])
}
data "n8n_roles" "all" {}
data "n8n_community_packages" "all" {}
data "n8n_insights_summary" "week" {}
data "n8n_security_audit" "database" {
  categories = ["database"]
}
data "n8n_security_audit" "instance" {
  categories              = ["instance"]
  days_abandoned_workflow = 30
}
data "n8n_executions" "failed" {
  status = "error"
  limit  = 5
}
` +
		output("owner", "data.n8n_user.owner.role") +
		output("pending", "data.n8n_user.owner.pending") +
		output("role", `contains(one([for r in data.n8n_roles.all.roles : r.scopes if r.slug == "global:owner"]), "tag:create")`) +
		output("packages", "length(data.n8n_community_packages.all.packages) >= 0") +
		output("insights", "data.n8n_insights_summary.week.failure_rate.unit") +
		output("audit", "can(keys(jsondecode(data.n8n_security_audit.database.report))) && can(keys(jsondecode(data.n8n_security_audit.instance.report)))") +
		output("executions", "length(data.n8n_executions.failed.executions) <= 5")
	dataTest(t, resource.TestStep{Config: cfg, Check: outputs(map[string]string{
		"owner": "global:owner", "pending": "false", "role": "true", "packages": "true", "insights": "ratio", "audit": "true", "executions": "true",
	})})
}

func TestAccData_lookupErrors(t *testing.T) {
	step := func(cfg, want string) resource.TestStep {
		return resource.TestStep{Config: cfg, ExpectError: regexp.MustCompile(want)}
	}
	name := randName()
	dataTest(t,
		step(`data "n8n_tag" "t" { name = "tfacc-none" }`, `(?s)no\s+tag.*"tfacc-none"`),
		step(`data "n8n_tag" "t" { id = "none" }`, `(?i)not\s+found`),
		step(`data "n8n_tag" "t" {}`, `only\s+one`),
		step("data \"n8n_tag\" \"t\" {\n  id = \"a\"\n  name = \"b\"\n}", `only\s+one`),
		step(`data "n8n_executions" "e" { limit = 0 }`, `at\s+least\s+1`),
		step(fmt.Sprintf(`
resource "n8n_workflow" "w" {
  count      = 2
  name       = %q
  definition = jsonencode({ nodes = [], connections = {} })
}
data "n8n_workflow" "w" {
  name       = n8n_workflow.w[0].name
  depends_on = [n8n_workflow.w]
}`, name), `(?s)2\s+workflows.*use\s+id`),
	)
}

// readData calls a data source directly, for answers that the test n8n cannot give.
func readData(t *testing.T, c *client.Client, name string, args map[string]attr.Value) (tfsdk.State, diag.Diagnostics) {
	t.Helper()
	ctx := context.Background()
	for _, create := range (&n8nProvider{}).DataSources(ctx) {
		d := create()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "n8n"}, &meta)
		if meta.TypeName != name {
			continue
		}
		var schema datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &schema)
		config := tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(schema.Schema.Type().TerraformType(ctx), nil)}
		for k, v := range args {
			if diags := config.SetAttribute(ctx, path.Root(k), v); diags.HasError() {
				t.Fatal(diags)
			}
		}
		d.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: c}, &datasource.ConfigureResponse{})
		resp := datasource.ReadResponse{State: tfsdk.State{Schema: schema.Schema}}
		d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config(config)}, &resp)
		return resp.State, resp.Diagnostics
	}
	t.Fatalf("there is no data source %s", name)
	return tfsdk.State{}, nil
}

func dataValue(t *testing.T, s tfsdk.State, at path.Path) string {
	t.Helper()
	var v attr.Value
	if diags := s.GetAttribute(context.Background(), at, &v); diags.HasError() {
		t.Fatal(diags)
	}
	return v.String()
}

// Folders need the free registration, which the test n8n does not have.
func TestData_folders(t *testing.T) {
	c, _ := fakeServer(t, map[string]string{
		"GET /projects/P/folders":    `{"count":2,"data":[{"id":"F2","name":"b","parentFolderId":"F1"},{"id":"F1","name":"a","parentFolderId":null}]}`,
		"GET /projects/P/folders/F2": `{"id":"F2","name":"b","parentFolderId":"F1"}`,
	})
	project := types.StringValue("P")
	list, diags := readData(t, c, "n8n_folders", map[string]attr.Value{"project_id": project})
	if diags.HasError() {
		t.Fatal(diags)
	}
	folders := path.Root("folders")
	if got := dataValue(t, list, folders.AtListIndex(0).AtName("name")) + dataValue(t, list, folders.AtListIndex(1).AtName("parent_folder_id")); got != `"a""F1"` {
		t.Errorf("folders = %s", got)
	}
	one, diags := readData(t, c, "n8n_folder", map[string]attr.Value{"project_id": project, "name": types.StringValue("b")})
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got := dataValue(t, one, path.Root("id")); got != `"F2"` {
		t.Errorf("id = %s", got)
	}
}

func TestData_executions(t *testing.T) {
	c, calls := fakeServer(t, map[string]string{"GET /executions": `{"data":[{"id":"9007199254740993","status":"error","mode":"webhook","workflowId":"W",` +
		`"startedAt":"2026-01-01T00:00:00.000Z","stoppedAt":null,"data":{"secret":"hush-hush"}}],"nextCursor":null}`})
	s, diags := readData(t, c, "n8n_executions", map[string]attr.Value{"workflow_id": types.StringValue("W")})
	if diags.HasError() {
		t.Fatal(diags)
	}
	first := path.Root("executions").AtListIndex(0)
	if got := dataValue(t, s, first.AtName("id")) + dataValue(t, s, first.AtName("stopped_at")); got != `"9007199254740993"<null>` {
		t.Errorf("execution = %s", got)
	}
	if strings.Contains(s.Raw.String(), "hush-hush") {
		t.Errorf("the state has the data of the run; calls: %s", calls())
	}
}

func TestData_communityPackages(t *testing.T) {
	c, _ := fakeServer(t, map[string]string{"GET /community-packages": `[{"packageName":"n8n-nodes-b","installedVersion":"1.0.0","updateAvailable":"1.1.0",` +
		`"failedLoading":true,"installedNodes":[{"name":"B","type":"n8n-nodes-b.b","latestVersion":1}]}]`})
	s, diags := readData(t, c, "n8n_community_packages", nil)
	if diags.HasError() {
		t.Fatal(diags)
	}
	first := path.Root("packages").AtListIndex(0)
	got := dataValue(t, s, first.AtName("version")) + dataValue(t, s, first.AtName("failed_loading")) + dataValue(t, s, first.AtName("node_types"))
	if got != `"1.0.0"true["n8n-nodes-b.b"]` {
		t.Errorf("package = %s", got)
	}
}
