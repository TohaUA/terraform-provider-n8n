# Data Tables, Community Packages and Users Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add `n8n_data_table`, `n8n_data_table_row`, `n8n_community_package` and `n8n_user`.

**Architecture:** One client file and one resource file per type, following `folders.go` and `folder_resource.go`. Column changes are computed by a pure function, so the order of API calls is unit-tested without n8n.

**Tech Stack:** As in the foundation plan; no new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-30-n8n-provider-design.md`, build step 3.

## Global Constraints

- All global constraints of `2026-12-30-foundation-and-core-resources.md` apply.
- Each resource has tests for create, update, import, an empty second plan, and deletion outside Terraform.
- Losing data (dropped column, deleted user) always shows a plan-time warning or error first.
- Users and community packages are tested only on the throwaway n8n, never on the owner's instance.
- Commits only after the owner agrees to them.

## Facts measured on n8n 3.7.6 (2026-12-30)

- Create table: 201 with `id`, `projectId` and `columns` in no particular order; sort by `index`. Zero columns are allowed. A name used twice in a project is 409.
- `GET /data-tables/{id}/columns` is a plain array. Adding with `index` shifts the others. PATCH with only `index` moves; an index past the end is 400. Column name `id` is 409 (reserved).
- Insert with `returnType: "all"` returns rows with a numeric `id`, starting at 1. Omitted columns are null. An empty string stays an empty string.
- `"7"` is accepted for a number and returned as `7`. 9007199254740993 comes back as 9007199254740992. `2026-01-02` comes back as `2026-01-02T00:00:00.000Z`. A wrong type or an unknown column is 400 with a clear message.
- Rows are read, updated and deleted by the filter `{"type":"and","filters":[{"columnName":"id","condition":"eq","value":1}]}`. Update accepts null to clear.
- Install, update and downgrade of a package take 2 to 4 s; the first call took 21 s. Installing an installed package is 400 `already installed`; a missing one on delete is 404. There is no GET for one package, only the list, which has `installedVersion` and `failedLoading`.
- Unverified packages: 400 `is not vetted for installation`; unverified versions: 400 `is not verified by n8n`.
- Invite takes an array and returns `[{user:{id,email,role,inviteAcceptUrl},error}]`. An email with a pending invite returns the same user again; an active user's email returns `[]`; both are 201. `global:chatUser` works without a licence.
- `GET /users/{id or email}?includeRole=true` works; a missing user is 404. DELETE is 204.

## Review Focus

- A column is renamed in the configuration: the plan warns that its data will be lost (Task 1).
- Columns are added, removed and reordered in one apply: the order is right and the kept columns keep their data (Task 1).
- A row holds `1.50`, `2026-01-02` or `TRUE`-like text: no permanent diff, or a clear error (Task 2).
- Somebody adds a user who already exists: Terraform refuses, and a later destroy cannot delete that account (Task 4).
- An install takes longer than the normal request timeout: the provider waits (Task 3).

---

### Task 1: `n8n_data_table`

**Files:** Create `internal/client/data_tables.go`, `internal/provider/data_table_resource.go`, `internal/provider/data_table_columns.go`, and a test beside each provider file. Modify `internal/provider/provider.go`.

**Interfaces:**
- Consumes: `Client.do`, `projectIDValidators()`, `idAttribute()`, `addAPIError`.
- Produces: `client.DataTable{ID, Name, ProjectID string; Columns []DataTableColumn}`, `client.DataTableColumn{ID, Name, Type string; Index int}`; `CreateDataTable(ctx, DataTableCreate) (*DataTable, error)`, `GetDataTable(ctx, id) (*DataTable, error)` (columns sorted by index), `RenameDataTable(ctx, id, name) error`, `DeleteDataTable(ctx, id) error`, `AddColumn(ctx, tableID, name, typ string, index int) error`, `MoveColumn(ctx, tableID, columnID string, index int) error`, `DeleteColumn(ctx, tableID, columnID string) error`; provider helper `planColumns(current []client.DataTableColumn, want []column) []columnStep`.

- [ ] **Step 1:** Unit test `TestPlanColumns`. It applies the returned steps to an in-memory list and asserts the final order and which column IDs survived. Cases: no change gives no steps; append; insert first; remove; swap two; `a,b,c` to `c,x,a`; type change of `b` gives a delete and an add of `b`; empty to two; two to empty.
- [ ] **Step 2:** Run it; expect a compile failure, then with a stub returning nil, failures in every case but "no change".
- [ ] **Step 3:** Implement `planColumns`: deletes first, then left to right, add or move whatever is not yet in place.
- [ ] **Step 4:** Acceptance tests. `_basic` (all four types, rename table, import by ID). `_columnsKeepData`: insert a row through the client, apply `a,b,c` to `c,x,a`, assert that the values of `a` and `c` are unchanged. `_droppedColumnWarns` (unit test on `droppedColumns(old, new) []string`: `["b"]` for a rename of `b` and for its type change). `_projectChangeIsAnError` (regex `cannot\s+move`). `_invalidColumns` (duplicate name; `id`, `createdAt`, `updatedAt`; `1abc`; each a plan-time error). `_disappears`.
- [ ] **Step 5:** Implement the resource. `columns` is a required ordered list of `name` and `type`. ModifyPlan warns with the names from `droppedColumns`. If a step fails midway, the next refresh reads the real columns.
- [ ] **Step 6:** Run `task test -- -run 'DataTable_|PlanColumns|DroppedColumns'` on Terraform and OpenTofu; expect PASS.

### Task 2: `n8n_data_table_row`

**Files:** Create `internal/client/data_table_rows.go`, `internal/provider/data_table_row_resource.go`, `internal/provider/row_values.go` and tests.

**Interfaces:**
- Consumes: `GetDataTable` for the column types.
- Produces: `InsertRow(ctx, tableID string, values map[string]any) (int64, error)`, `GetRow(ctx, tableID string, id int64) (map[string]any, error)` (an empty result is `IsNotFound`), `UpdateRow`, `DeleteRow`; `encodeValue(typ, s string) (any, error)`, `sameValue(typ, configured string, remote any) bool`, `formatValue(typ string, remote any) string`.

- [ ] **Step 1:** Unit tests with literals. `encodeValue`: number `1.50`, boolean only `true` or `false` (`TRUE` and `yes` are errors), date as RFC 3339 or `YYYY-MM-DD`, string as is. `sameValue`: `1.50` equals 1.5; `2026-01-02` equals `2026-01-02T00:00:00.000Z`; `2026-01-02T02:00:00+02:00` equals the same; `9007199254740993` equals 9007199254740992; `""` does not equal null.
- [ ] **Step 2:** Run; expect FAIL. Implement; expect PASS.
- [ ] **Step 3:** Acceptance tests: `_basic` (four types, update one, remove a key and assert null in n8n, import by `data_table_id/row_id`), `_emptySecondPlan` for the values above, `_ignoresOtherColumns` (a column set outside Terraform and absent from `values` is no drift), `_unknownColumn` (error names the column), `_disappears`, `_tableChangeReplaces`.
- [ ] **Step 4:** Implement. `values` is a map of strings; a null value clears the column. State keeps the configured spelling while `sameValue` holds. A new `data_table_id` replaces the row. Import stores every non-null value.
- [ ] **Step 5:** Run the tests on both tools; expect PASS.

### Task 3: `n8n_community_package`

**Files:** Create `internal/client/community_packages.go`, `internal/provider/community_package_resource.go` and tests.

**Interfaces:**
- Produces: `InstallPackage(ctx, name, version) error`, `GetPackage(ctx, name) (*CommunityPackage, error)` (from the list; absent is `IsNotFound`), `UpdatePackage(ctx, name, version) error`, `UninstallPackage(ctx, name) error`; all but the read use a 5 minute timeout.

- [ ] **Step 1:** Client test: a server slower than the default timeout still succeeds for install. Acceptance tests with the verified package `n8n-nodes-ticktick`: `_basic` (2.2.0, then 2.2.2 in place, back to 2.2.0, import by name), `_alreadyInstalled` (error suggests import), `_unverified` (error names `N8N_UNVERIFIED_PACKAGES_ENABLED`), `_invalidVersion` (`latest`, `^1.0.0`, `1.2` are plan-time errors), `_disappears`. These tests share one package, so they do not run in parallel with each other.
- [ ] **Step 2:** Run; expect FAIL. Implement; `failedLoading` gives a warning on read. Expect PASS on both tools, run one after the other because the package is shared.

### Task 4: `n8n_user`

**Files:** Create `internal/client/users.go`, `internal/provider/user_resource.go` and tests.

**Interfaces:**
- Produces: `InviteUser(ctx, email, role string) (*User, error)`, `GetUser(ctx, idOrEmail string) (*User, error)`, `DeleteUser(ctx, id, transferProjectID string) error`; `User{ID, Email, Role string; IsPending bool}` with no field for the invite link.

- [ ] **Step 1:** Client tests: an `error` inside a 201 becomes a Go error, and so does `[]`; the invite link appears in no error text. Acceptance tests: `_basic` (default role, `is_pending` true, import by ID), `_chatUser`, `_existingIsRefused` (invite through the client first; error suggests import; the user still exists afterwards), `_emailChangeIsAnError`, `_roleChangeIsAnError`, `_adminIsRejected` (plan-time), `_emailCaseIsIgnored`, `_transferOnDelete` (recording proxy sees `transferId`), `_disappears`, `_inviteLinkNotInState`.
- [ ] **Step 2:** Run; expect FAIL. Implement. A destroy plan without `transfer_to_project_id` warns that the user's workflows and credentials are deleted too. Expect PASS on both tools.

### Task 5: Leftovers from the foundation

**Files:** Modify `internal/jsonsubset/jsonsubset.go`, `internal/provider/workflow_definition.go`, `workflow_resource.go`, `credential_resource.go`, `.github/workflows/release.yml`, and the tests.

- [ ] **Step 1:** Large numbers. n8n rounds numbers to float64, so a comparison with n8n's copy treats values with the same float64 as equal (`9007199254740993` and `9007199254740992`). The comparison of configuration with state stays exact. Unit tests for both directions.
- [ ] **Step 2:** Blank text. A workflow or credential `description` of only whitespace is a plan-time error. Measure first what n8n does with it for workflows.
- [ ] **Step 3:** Renamed nodes. A node without an `id` whose name disappears from the definition, while a new node without an `id` appears, gives a plan-time warning: it gets a new ID, and a webhook possibly a new address. Pure function `renamedNodes(old, updated []any) []string` with unit tests; nodes with an `id` give no warning.
- [ ] **Step 4:** Release gate. The release job stops unless the CI workflow has a successful `push` run for exactly `github.sha`. It needs only `actions: read` on top. Check with actionlint, and run the query against the real repository.

### Task 6: Docs, review and checks

- [ ] **Step 1:** Add examples and import commands for the four resources, update the README table, and run `task generate-docs`.
- [ ] **Step 2:** Run `task lint`, the unit tests with `-race`, and the full suite on Terraform and OpenTofu.
- [ ] **Step 3:** Live check on the owner's instance for one `tfacc_` data table with one row only: create, change, second plan empty, destroy; table counts equal before and after.
- [ ] **Step 4:** One fresh reviewer over the whole change, then one fix pass with a failing test first for each fix.
- [ ] **Step 5:** Ask the owner before committing and pushing.
