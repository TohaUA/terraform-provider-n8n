package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

const defaultDataLimit = 100

const needsAdmin = "Needs an API key of the instance owner or an admin."

// collection declares a pair of data sources: one object, and the list of all.
type collection struct {
	singular, plural string
	// what and whats name the objects in texts.
	what, whats string
	note        string
	path        string
	// scope has the arguments that both data sources need.
	scope []dataArgument
	// filters narrow down the list.
	filters []dataArgument
	// lookup is the field that finds a single object besides its ID.
	lookup    string
	lookupKey string
	// anyCase marks a lookup in which upper and lower case do not matter.
	anyCase bool
	query   url.Values
	fields  []dataField
	// list replaces the usual way to list objects. The text is the value of the
	// lookup, or empty for all.
	list func(context.Context, *client.Client, dataInput, string) ([]map[string]any, error)
	get  func(context.Context, *client.Client, dataInput, string) (map[string]any, error)
}

func (c collection) listObjects(ctx context.Context, api *client.Client, in dataInput, value string) ([]map[string]any, error) {
	var found []map[string]any
	var err error
	if c.list != nil {
		found, err = c.list(ctx, api, in, value)
	} else {
		q := in.query()
		for k, v := range c.query {
			q[k] = v
		}
		found, err = api.ListObjects(ctx, 0, q, c.path)
	}
	// n8n's own order can change with every edit, which would show in plans.
	slices.SortStableFunc(found, func(a, b map[string]any) int {
		return cmp.Or(cmp.Compare(fmt.Sprint(a[c.lookupKey]), fmt.Sprint(b[c.lookupKey])), cmp.Compare(fmt.Sprint(a["id"]), fmt.Sprint(b["id"])))
	})
	return found, err
}

func (c collection) getObject(ctx context.Context, api *client.Client, in dataInput, id string) (map[string]any, error) {
	if c.get != nil {
		return c.get(ctx, api, in, id)
	}
	v, err := api.GetAny(ctx, c.query, c.path, id)
	if err != nil {
		return nil, err
	}
	object, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("n8n returned an unexpected answer: %T", v)
	}
	return object, nil
}

func (c collection) find(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
	if id := in.text("id"); id != "" {
		return c.getObject(ctx, api, in, id)
	}
	want := in.text(c.lookup)
	all, err := c.listObjects(ctx, api, in, want)
	if err != nil {
		return nil, err
	}
	var ids []string
	var match map[string]any
	for _, i := range all {
		value, _ := i[c.lookupKey].(string)
		if value == want || c.anyCase && strings.EqualFold(value, want) {
			id, _ := i["id"].(string)
			ids, match = append(ids, id), i
		}
	}
	switch len(ids) {
	case 0:
		return nil, fmt.Errorf("there is no %s with the %s %q, or the API key cannot see it", c.what, c.lookup, want)
	case 1:
		// Some API keys can list objects, but not read a single one.
		if !slices.ContainsFunc(c.fields, func(f dataField) bool { return f.detail }) {
			return match, nil
		}
		return c.getObject(ctx, api, in, ids[0])
	default:
		return nil, fmt.Errorf("%d %s have the %s %q; use id to choose one of these: %s",
			len(ids), c.whats, c.lookup, want, strings.Join(ids, ", "))
	}
}

func (c collection) definitions() []dataDefinition {
	either := []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot(c.lookup)), stringvalidator.LengthAtLeast(1)}
	exact := "Exact " + c.lookup + " of the " + c.what + ". It is an error if several have it."
	if c.anyCase {
		exact = c.lookup + " of the " + c.what + ". Upper and lower case do not matter."
		exact = strings.ToUpper(exact[:1]) + exact[1:]
	}
	single := append(slices.Clone(c.scope),
		dataArgument{name: "id", doc: "ID of the " + c.what + ". Set either this or `" + c.lookup + "`.", validators: either},
		dataArgument{name: c.lookup, doc: exact})
	listed := slices.DeleteFunc(slices.Clone(c.fields), func(f dataField) bool { return f.detail })
	note := ""
	if c.note != "" {
		note = "\n\n" + c.note
	}
	return []dataDefinition{
		{
			name: c.singular, doc: "One " + c.what + ", found by its ID or " + c.lookup + "." + note, arguments: single, fields: c.fields, read: c.find,
		},
		{
			name: c.plural, doc: "All " + c.whats + " that the API key can see." + note,
			arguments: append(slices.Clone(c.scope), c.filters...),
			fields:    []dataField{{name: c.plural, kind: objectsValue, key: c.plural, doc: "The " + c.whats + ", sorted by " + c.lookup + ".", fields: listed}},
			read: func(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
				found, err := c.listObjects(ctx, api, in, "")
				return map[string]any{c.plural: found}, err
			},
		},
	}
}

func text(name, key, doc string) dataField { return dataField{name: name, key: key, doc: doc} }

func flag(name, key, doc string) dataField {
	return dataField{name: name, key: key, doc: doc, kind: boolValue}
}

func detail(f dataField) dataField {
	f.detail = true
	return f
}

func createdAndUpdated() []dataField {
	return []dataField{text("created_at", "createdAt", "When it was created."), text("updated_at", "updatedAt", "When it was last changed.")}
}

func withTimes(fields ...dataField) []dataField { return append(fields, createdAndUpdated()...) }

func isLive(item map[string]any) any { return item["activeVersionId"] != nil }

func objects(v any) []map[string]any {
	list, _ := v.([]any)
	out := []map[string]any{}
	for _, i := range list {
		if m, ok := i.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// owner returns the key of the project that owns a shared object.
func owner(role, key string) func(map[string]any) any {
	return func(item map[string]any) any {
		for _, s := range objects(item["shared"]) {
			if s["role"] == role {
				return s[key]
			}
		}
		return nil
	}
}

func pluck(list, key string) func(map[string]any) any {
	return func(item map[string]any) any {
		out := []any{}
		for _, i := range objects(item[list]) {
			out = append(out, i[key])
		}
		return out
	}
}

func projectFilter(whats string) dataArgument {
	return dataArgument{name: "project_id", query: "projectId", doc: "Only " + whats + " of this project.", validators: projectIDValidators()}
}

func collections() []collection {
	folderProject := dataArgument{name: "project_id", required: true, validators: projectIDValidators(),
		doc: "Project that owns the folders. `project_id` of another resource, such as `n8n_workflow`, gives the ID."}
	return []collection{
		{
			singular: "workflow", plural: "workflows", what: "workflow", whats: "workflows", path: "workflows", lookup: "name", lookupKey: "name",
			note:  "The nodes are left out, because they can hold private data.",
			query: url.Values{"excludePinnedData": {"true"}},
			filters: []dataArgument{
				{name: "tags", kind: textsValue, query: "tags", doc: "Only workflows with all of these tags, given by name.",
					validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[^,]*$`), "must not contain a comma, because n8n reads it as the start of the next tag")}},
				{name: "published", kind: boolValue, query: "active", doc: "Only workflows that are published, or that are not."},
				projectFilter("workflows"),
			},
			list: func(ctx context.Context, api *client.Client, in dataInput, name string) ([]map[string]any, error) {
				q := in.query()
				q.Set("excludePinnedData", "true")
				q.Set("includeParentFolder", "true")
				if client.CanFilterByName(name) {
					q.Set("name", name)
				}
				return api.ListObjects(ctx, 0, q, "workflows")
			},
			fields: withTimes(
				text("id", "id", "Workflow ID."), text("name", "name", "Workflow name."),
				detail(text("description", "description", "Description.")),
				dataField{name: "published", kind: boolValue, value: isLive, doc: "Whether a version of the workflow is live."},
				flag("archived", "isArchived", "Whether the workflow is archived."),
				dataField{name: "tags", kind: textsValue, value: pluck("tags", "name"), doc: "Names of the tags."},
				dataField{name: "project_id", value: owner("workflow:owner", "projectId"), doc: "Project that owns the workflow."},
				text("folder_id", "parentFolder.id", "Folder that holds the workflow, if any."),
			),
		},
		{
			singular: "credential", plural: "credentials", what: "credential", whats: "credentials", path: "credentials", lookup: "name", lookupKey: "name",
			note: "Only information about the credential. n8n never returns its secret data. " + needsAdmin,
			fields: withTimes(
				text("id", "id", "Credential ID."), text("name", "name", "Credential name."), text("type", "type", "Credential type, such as `httpBasicAuth`."),
				detail(text("description", "description", "Description.")),
				dataField{name: "project_id", value: owner("credential:owner", "id"),
					doc: "Project that owns the credential. Empty when the API key lacks the scope to list credentials."},
			),
			// Only the list has the project, and only the object has the description.
			get: func(ctx context.Context, api *client.Client, _ dataInput, id string) (map[string]any, error) {
				v, err := api.GetAny(ctx, nil, "credentials", id)
				if err != nil {
					return nil, err
				}
				object, ok := v.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("n8n returned an unexpected answer: %T", v)
				}
				all, err := api.ListObjects(ctx, 0, nil, "credentials")
				if client.IsForbidden(err) {
					return object, nil
				}
				for _, i := range all {
					if i["id"] == id {
						object["shared"] = i["shared"]
					}
				}
				return object, err
			},
		},
		{
			singular: "tag", plural: "tags", what: "tag", whats: "tags", path: "tags", lookup: "name", lookupKey: "name",
			fields: withTimes(text("id", "id", "Tag ID."), text("name", "name", "Tag name.")),
		},
		{
			singular: "user", plural: "users", what: "user", whats: "users", path: "users", lookup: "email", lookupKey: "email", anyCase: true,
			note:    "Names and email addresses become part of the Terraform state.",
			query:   url.Values{"includeRole": {"true"}},
			filters: []dataArgument{projectFilter("users")},
			fields: withTimes(
				text("id", "id", "User ID."), text("email", "email", "Email address, in lower case."),
				text("first_name", "firstName", "First name."), text("last_name", "lastName", "Last name."),
				text("role", "role", "Role in the instance, such as `global:member`."),
				flag("pending", "isPending", "Whether the invite has not been accepted yet."),
				flag("mfa_enabled", "mfaEnabled", "Whether two-factor authentication is on."),
			),
		},
		{
			singular: "folder", plural: "folders", what: "folder", whats: "folders", lookup: "name", lookupKey: "name",
			note:  "Folders are free, but the instance must be registered for the Community edition.",
			scope: []dataArgument{folderProject},
			list: func(ctx context.Context, api *client.Client, in dataInput, name string) ([]map[string]any, error) {
				return api.ListFolders(ctx, in.text("project_id"), name)
			},
			get: func(ctx context.Context, api *client.Client, in dataInput, id string) (map[string]any, error) {
				v, err := api.GetAny(ctx, nil, "projects", in.text("project_id"), "folders", id)
				object, _ := v.(map[string]any)
				return object, err
			},
			fields: withTimes(
				text("id", "id", "Folder ID."), text("name", "name", "Folder name."),
				text("parent_folder_id", "parentFolderId", "Folder that holds this one. Empty at the top level."),
			),
		},
		{
			singular: "data_table", plural: "data_tables", what: "data table", whats: "data tables", path: "data-tables", lookup: "name", lookupKey: "name",
			fields: withTimes(
				text("id", "id", "Table ID."), text("name", "name", "Table name."), text("project_id", "projectId", "Project that owns the table."),
				dataField{name: "columns", kind: objectsValue, doc: "The columns, in the order of the table.",
					fields: []dataField{text("name", "name", "Column name."), text("type", "type", "`string`, `number`, `boolean` or `date`.")},
					value: func(item map[string]any) any {
						columns := objects(item["columns"])
						index := func(m map[string]any) int64 {
							n, _ := m["index"].(json.Number)
							i, _ := n.Int64()
							return i
						}
						slices.SortStableFunc(columns, func(a, b map[string]any) int { return cmp.Compare(index(a), index(b)) })
						return columns
					}},
			),
		},
		{
			singular: "agent", plural: "agents", what: "AI agent", whats: "AI agents", path: "agents", lookup: "name", lookupKey: "name",
			note:    "`n8n_agent` puts the whole configuration into the Terraform state, with its instructions and server addresses.",
			filters: []dataArgument{projectFilter("agents")},
			fields: withTimes(
				text("id", "id", "Agent ID."), text("name", "name", "Agent name."), text("project_id", "projectId", "Project that owns the agent."),
				dataField{name: "published", kind: boolValue, value: isLive, doc: "Whether a version of the agent is live."},
				flag("archived", "isArchived", "Whether the agent is archived."),
				flag("available_in_mcp", "availableInMCP", "Whether MCP clients can use the agent."),
				detail(dataField{name: "config", key: "config", kind: jsonValue, doc: "Agent configuration as JSON."}),
			),
		},
		{
			singular: "skill", plural: "skills", what: "skill", whats: "skills", path: "skills", lookup: "name", lookupKey: "name",
			filters: []dataArgument{projectFilter("skills")},
			fields: withTimes(
				text("id", "id", "Skill ID."), text("name", "name", "Skill name."), text("description", "description", "What the skill is for."),
				text("scope", "scope", "`instance` or `project`."), text("project_id", "projectId", "Project that owns the skill. Empty for the scope `instance`."),
				text("source", "source", "How the skill was created, such as `ui`, `api` or `github`."),
				flag("available_to_assistant", "availableToAssistant", "Whether n8n's AI assistant can use the skill."),
				flag("available_to_mcp", "availableToMCP", "Whether MCP clients can use the skill."),
				detail(text("instructions", "instructions", "The instructions.")),
			),
		},
	}
}

func limitArgument(whats string) dataArgument {
	return dataArgument{name: "limit", kind: intValue, doc: fmt.Sprintf("How many %s to read at most. Defaults to `%d`.", whats, defaultDataLimit)}
}

func limitOf(in dataInput) int {
	if n := in.int("limit"); n > 0 {
		return int(n)
	}
	return defaultDataLimit
}

func insightField(name, key, doc string) dataField {
	return dataField{name: name, key: key, kind: objectValue, doc: doc, fields: []dataField{
		{name: "value", key: "value", kind: floatValue, doc: "The value."},
		{name: "deviation", key: "deviation", kind: floatValue, doc: "Difference from the period before. Empty when there is nothing to compare."},
		text("unit", "unit", "Unit of the value."),
	}}
}

func rowFields() []dataField {
	return []dataField{
		{name: "id", key: "id", kind: intValue, doc: "Row ID."},
		text("created_at", "createdAt", "When n8n created the row."), text("updated_at", "updatedAt", "When the row was last changed."),
		{name: "values", kind: textMapValue, doc: "Values by column name, written as strings. An empty cell is `null`.", value: func(item map[string]any) any {
			out := map[string]any{}
			for k, v := range item {
				if k != "id" && k != "createdAt" && k != "updatedAt" {
					out[k] = v
				}
			}
			return out
		}},
	}
}

func otherDataSources() []dataDefinition {
	return []dataDefinition{
		{
			name: "data_table_rows", doc: "Rows of a data table, in the order of their IDs. The values become part of the Terraform state.",
			arguments: []dataArgument{
				{name: "data_table_id", required: true, doc: "Table that holds the rows."},
				{name: "filter", query: "filter", doc: "Only rows that match this filter, as JSON, for example " +
					"`jsonencode({ type = \"and\", filters = [{ columnName = \"code\", condition = \"eq\", value = \"UA\" }] })`."},
				limitArgument("rows"),
			},
			fields: []dataField{{name: "rows", key: "rows", kind: objectsValue, doc: "The rows.", fields: rowFields()}},
			read: func(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
				q := in.query()
				q.Set("sortBy", "id:asc")
				rows, err := api.ListObjects(ctx, limitOf(in), q, "data-tables", in.text("data_table_id"), "rows")
				return map[string]any{"rows": rows}, err
			},
		},
		{
			name: "executions", doc: "Executions of workflows, newest first. Running ones are included only with `status = \"running\"`. The data of the runs is left out, because it can hold secrets.",
			arguments: []dataArgument{
				{name: "status", query: "status", doc: "Only executions with this status, such as `error` or `success`."},
				{name: "workflow_id", query: "workflowId", doc: "Only executions of this workflow."},
				projectFilter("executions"),
				{name: "started_after", query: "startedAfter", doc: "Only executions that started after this time, such as `2026-01-02T15:04:05Z`."},
				{name: "started_before", query: "startedBefore", doc: "Only executions that started before this time."},
				limitArgument("executions"),
			},
			fields: []dataField{{name: "executions", key: "executions", kind: objectsValue, doc: "The executions.", fields: []dataField{
				text("id", "id", "Execution ID."), text("workflow_id", "workflowId", "Workflow that ran."),
				text("status", "status", "Status, such as `success` or `error`."), text("mode", "mode", "What started it, such as `webhook` or `manual`."),
				text("started_at", "startedAt", "When it started."), text("stopped_at", "stoppedAt", "When it ended. Empty while it runs."),
				text("retry_of", "retryOf", "Execution that this one repeats, if any."),
				text("retry_success_id", "retrySuccessId", "Successful repeat of this execution, if any."),
			}}},
			read: func(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
				found, err := api.ListObjects(ctx, limitOf(in), in.query(), "executions")
				return map[string]any{"executions": found}, err
			},
		},
		{
			name: "credential_schema", doc: "The fields of a credential type, for writing `data_wo` of `n8n_credential`.",
			arguments: []dataArgument{{name: "type", required: true, doc: "Credential type, such as `httpBasicAuth`."}},
			fields:    []dataField{{name: "schema", key: "schema", kind: jsonValue, doc: "JSON schema of the credential data."}},
			read: func(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
				v, err := api.GetAny(ctx, nil, "credentials", "schema", in.text("type"))
				return map[string]any{"schema": v}, err
			},
		},
		{
			name: "community_packages", doc: "Installed community packages. " + needsAdmin,
			fields: []dataField{{name: "packages", key: "packages", kind: objectsValue, doc: "The packages, sorted by name.", fields: []dataField{
				text("name", "packageName", "npm package name."), text("version", "installedVersion", "Installed version."),
				text("update_available", "updateAvailable", "Newer version, if there is one."),
				flag("failed_loading", "failedLoading", "Whether n8n could not load the package."),
				{name: "node_types", kind: textsValue, value: pluck("installedNodes", "type"), doc: "Types of the nodes that the package adds."},
			}}},
			read: func(ctx context.Context, api *client.Client, _ dataInput) (map[string]any, error) {
				v, err := api.GetAny(ctx, nil, "community-packages")
				found := objects(v)
				slices.SortFunc(found, func(a, b map[string]any) int {
					return cmp.Compare(fmt.Sprint(a["packageName"]), fmt.Sprint(b["packageName"]))
				})
				return map[string]any{"packages": found}, err
			},
		},
		{
			name: "roles", doc: "Roles that n8n knows, with their permissions. " + needsAdmin,
			fields: []dataField{{name: "roles", key: "roles", kind: objectsValue, doc: "The roles.", fields: []dataField{
				text("slug", "slug", "Identifier, such as `global:member`."), text("name", "displayName", "Name shown in n8n."),
				text("description", "description", "Description."), text("type", "roleType", "What the role applies to: `global` or `project`."),
				flag("licensed", "licensed", "Whether the licence of the instance includes the role."),
				{name: "scopes", key: "scopes", kind: textsValue, doc: "Permissions of the role."},
			}}},
			read: func(ctx context.Context, api *client.Client, _ dataInput) (map[string]any, error) {
				v, err := api.GetAny(ctx, nil, "roles")
				byType, _ := v.(map[string]any)
				return map[string]any{"roles": append(objects(byType["global"]), objects(byType["project"])...)}, err
			},
		},
		{
			name: "insights_summary", doc: "Summary of production executions. Without a licence, n8n shows only a short period, so a longer one is an error. " + needsAdmin,
			arguments: []dataArgument{
				{name: "start_date", query: "startDate", doc: "Start of the period, such as `2026-01-02T00:00:00Z`. Defaults to seven days ago."},
				{name: "end_date", query: "endDate", doc: "End of the period. Defaults to now."},
				projectFilter("executions"),
			},
			fields: []dataField{
				insightField("total", "total", "Number of executions."), insightField("failed", "failed", "Number of failed executions."),
				insightField("failure_rate", "failureRate", "Share of failed executions."), insightField("time_saved", "timeSaved", "Time saved."),
				insightField("average_run_time", "averageRunTime", "Average run time."),
			},
			read: func(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
				v, err := api.GetAny(ctx, in.query(), "insights", "summary")
				found, _ := v.(map[string]any)
				return found, err
			},
		},
		{
			name: "security_audit", doc: "Runs n8n's security audit and returns its report. The audit runs on every plan. " + needsAdmin,
			arguments: []dataArgument{
				{name: "categories", kind: textsValue, doc: "What to check: `credentials`, `database`, `nodes`, `filesystem` or `instance`. Defaults to all."},
				{name: "days_abandoned_workflow", kind: intValue, doc: "After how many days without an execution a workflow counts as abandoned. Defaults to n8n's setting."},
			},
			fields: []dataField{{name: "report", key: "report", kind: jsonValue, doc: "The report as a JSON object: title to findings. `{}` when there are none."}},
			read: func(ctx context.Context, api *client.Client, in dataInput) (map[string]any, error) {
				report, err := api.SecurityAudit(ctx, in.texts("categories"), in.int("days_abandoned_workflow"))
				return map[string]any{"report": report}, err
			},
		},
	}
}

func allDataSources() []dataDefinition {
	var out []dataDefinition
	for _, c := range collections() {
		out = append(out, c.definitions()...)
	}
	return append(out, otherDataSources()...)
}
