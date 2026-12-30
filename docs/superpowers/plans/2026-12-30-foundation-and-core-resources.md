# Foundation and Core Resources Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A working n8n provider with tags, workflows, credentials and folders, tested against a real n8n 3.7.6.

**Architecture:** `internal/client` is a small typed HTTP client with no Terraform knowledge. `internal/provider` holds one file per resource on terraform-plugin-framework, protocol 6. `internal/jsonsubset` holds the JSON comparison shared by workflows and, later, agents.

**Tech Stack:** Go 1.27.5; terraform-plugin-framework v1.19.0, -framework-validators v0.19.0, -go v0.31.0, -log v0.11.0, -testing v1.16.0; tfplugindocs v0.25.0.

**Spec:** `docs/superpowers/specs/2026-12-30-n8n-provider-design.md`. This plan covers its build steps 1 and 2. Steps 3 to 7 get their own plans.

## Global Constraints

- Minimum n8n 3.7.6; Terraform 1.11 or OpenTofu 1.11.
- Module `github.com/tohaua/terraform-provider-n8n`; registry address `registry.terraform.io/tohaua/n8n`.
- Never log request bodies, response bodies or the API key.
- No data loss as a side effect: replacement never happens where the spec says plan-time error.
- A second plan after apply is empty.
- Expected values in tests are literals. Test object names start with `tfacc-` and are randomised.
- Comments explain why, never what. Licence MPL-2.0.
- Commits only after the owner agrees to them.

## Facts measured on n8n 3.7.6 (2026-12-30)

- POST and PUT `/workflows` reject unknown keys and read-only keys such as `meta` with 400.
- n8n adds `id` and `webhookId` to nodes that lack them.
- PUT merges `settings`: an omitted key keeps its old value. `timezone: "DEFAULT"` clears it.
  `executionTimeout: -1` is kept by POST and dropped by PUT.
- Publish returns 200 at once; `publication-status` then reports `in_progress`.
- PUT with `publishIfActive=false` on a live workflow leaves `activeVersionId` behind `versionId`.
- PUT on an archived workflow is a 400. DELETE works without archiving.
- PATCH credential with only `name` succeeds without `data`. PUT tag omits `createdAt`.
- GET credential has no project; the list has `shared[].id` with role `credential:owner`.
- Duplicate tag: 409. Unlicensed: 403 `Your license does not allow for feat:<x>. ...`. Bad key: 401.
- Repeating a POST with the same `Idempotency-Key` returns the first response.

## Review Focus

- A file exported from the n8n UI, with `id`, `meta`, `tags` and `versionId` in it, applies cleanly (Task 4).
- A workflow containing two nodes with the same name, or no nodes, neither panics nor loops in the diff (Task 3).
- `base_url` given with a trailing slash or with `/api/v1` already on it still works (Task 1).
- An object deleted in the UI is recreated by the next apply, not an error (Tasks 2, 4, 5).
- A large integer inside workflow JSON is not rounded (Task 3).

---

### Task 1: HTTP client

**Files:** Create `go.mod`, `LICENSE`, `.gitignore`, `internal/client/client.go`, `internal/client/errors.go`; Test `internal/client/client_test.go`

**Interfaces — Produces:**
- `type Config struct { BaseURL, APIKey, UserAgent string; InsecureSkipVerify bool; MaxRetries int; RetryBaseDelay, Timeout time.Duration }`, `func New(Config) (*Client, error)`
- `func (c *Client) do(ctx context.Context, r request) error` with `type request struct { method, path string; query url.Values; in, out any; idempotent bool }`; `idempotent` on a POST adds an `Idempotency-Key`
- `func listAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error)`
- `type APIError struct { StatusCode int; Method, Path, Message string }`; `IsNotFound(error) bool`, `IsConflict(error) bool`, `UnlicensedFeature(error) (string, bool)`

- [ ] **Step 1: Failing tests** with `httptest`:
  - `TestNew_NormalisesBaseURL`: `http://h`, `http://h/`, `http://h/api/v1`, `http://h/n8n/` give `http://h/api/v1` (three times) and `http://h/n8n/api/v1`; `""`, `h:5678` and `ftp://h` are errors.
  - `TestDo_SendsKeyAndUserAgent`: headers `X-N8N-API-KEY` and `User-Agent` have the configured values.
  - `TestDo_RetriesGetOn503And429`: 503, then 429 with `Retry-After: 0`, then 200; three calls, success.
  - `TestDo_PostRetryReusesIdempotencyKey`: 503 then 201; both keys equal and non-empty.
  - `TestDo_PostWithoutIdempotencyIsNotRetried`: one call only on 503.
  - `TestDo_CancelledContextStopsRetrying`: returns `context.Canceled`.
  - `TestListAll_FollowsCursor`: two pages, `limit=250` on both, second carries `cursor=c2`.
  - `TestErrors`: 404 is not found; the measured 403 text gives feature `feat:folders`; a non-JSON 502 body still gives a useful message; no error text contains the API key.
- [ ] **Step 2:** `go test ./internal/client/` fails to compile.
- [ ] **Step 3:** Implement. Retry 429, 502, 503, 504 and transport errors; 4 retries, exponential from 500 ms, capped at 30 s, `Retry-After` wins. 30 s timeout per attempt.
- [ ] **Step 4:** `go test -race ./internal/client/` passes.

### Task 2: Provider and `n8n_tag`

**Files:** Create `main.go`, `internal/provider/{provider,errors,tag_resource}.go`, `internal/client/tags.go`, `docker-compose.yml`, `Taskfile.yml`, `terraform-registry-manifest.json`; Test `internal/provider/{provider_test,tag_resource_test}.go`. Existing: `tests/bootstrap-n8n.sh`

**Interfaces**
- Consumes: Task 1.
- Produces: `func New(version string) func() provider.Provider`; `func configureClient(any, *diag.Diagnostics) *client.Client`; `func addAPIError(*diag.Diagnostics, action string, error)`; test helpers `testAccFactories`, `testAccClient(t) *client.Client`, `testAccPreCheck(t)`, `randName() string`; client `CreateTag/GetTag/UpdateTag/DeleteTag`.

- [ ] **Step 1: Failing tests:** `TestProvider_Schema` (framework validation passes); `TestAccTag_basic` (create, empty plan, rename keeps the ID, import); `TestAccTag_disappears` (deleted through the client, next plan is non-empty and apply recreates it); `TestAccProvider_missingKey` (error matches `N8N_API_KEY`).
- [ ] **Step 2:** `task test` fails.
- [ ] **Step 3:** Implement. `base_url` and `api_key` fall back to `N8N_BASE_URL` and `N8N_API_KEY`; an unknown value is an attribute error. `addAPIError` explains unlicensed features, a missing scope and 401 in plain words. `task test` starts the container, bootstraps it and runs with `TF_ACC=1`.
- [ ] **Step 4:** `task test` passes with Terraform, and again with `TF_ACC_TERRAFORM_PATH=$(which tofu)`.

### Task 3: JSON subset comparison

**Files:** Create `internal/jsonsubset/jsonsubset.go`; Test `internal/jsonsubset/jsonsubset_test.go`

**Interfaces — Produces:**
- `func Contains(remote, configured any) bool`: every key in `configured` exists in `remote` with an equal value, recursively. Arrays need equal length and compare by index.
- `func Decode(string) (any, error)`: uses `json.Number`.
- `func ContainsJSON(remote, configured string) (bool, error)`

- [ ] **Step 1: Failing table tests:** key order; added keys at any depth; changed value; removed key; longer or shorter array; `1` equals `1.0`; `9007199254740993` differs from `9007199254740992`; null equals null but not absent; empty nodes; duplicate node names; invalid JSON is an error.
- [ ] **Steps 2-4:** fail, implement, `go test ./internal/jsonsubset/` passes.

### Task 4: `n8n_workflow`

**Files:** Create `internal/client/workflows.go`, `internal/provider/{workflow_resource,workflow_definition}.go`; Test beside each, plus `internal/provider/testdata/ui_export.json`

**Interfaces**
- Consumes: Tasks 1 to 3.
- Produces: client `CreateWorkflow/GetWorkflow/UpdateWorkflow(ctx, id, body, publish bool)/DeleteWorkflow/PublishWorkflow/UnpublishWorkflow/UnarchiveWorkflow/TransferWorkflow/SetWorkflowTags/WorkflowPublicationStatus`; `func normalizeDefinition(string) (map[string]any, error)`; `func carryNodeIDs(configured, remote []any)`; `func reconcileDefinition(prior, remote string) (string, error)`; `func removedSettings(old, new map[string]any) []string`

- [ ] **Step 1: Failing unit tests:**
  - `normalizeDefinition` keeps only `nodes`, `connections`, `settings`, `nodeGroups`, `pinData`; defaults missing `settings` to `{}`; missing `nodes` or `connections` is an error.
  - `carryNodeIDs` copies `id` and `webhookId` by node name, only where absent and only if the name is unique on both sides, so updates do not change IDs n8n generated.
  - `reconcileDefinition` returns `prior` when it is still contained in `remote`, otherwise the normalised remote. A configured setting missing from the remote is not drift.
  - `removedSettings` returns sorted key names.
- [ ] **Step 2: Failing acceptance tests:** `TestAccWorkflow_basic` (create, empty plan, change a node, reformatted JSON gives an empty plan, import); `_published` (publish, update stays live with `activeVersionId == versionId`, unpublish); `_uiExport`; `_tags`; `_driftInNode` (changed through the client, plan non-empty, apply restores); `_draftOnLive` (plan non-empty); `_archived` (apply unarchives); `_disappears`.
- [ ] **Step 3:** Implement. The plan modifier on `definition` keeps the state value when both normalise to the same document. `ModifyPlan` warns with the name of each removed setting. Publishing polls every second for up to 2 minutes; a 404 there means the publish result stands. If a step after create fails, state is saved first so the workflow is not orphaned.
- [ ] **Step 4:** `task test` passes.

### Task 5: `n8n_credential`

**Files:** Create `internal/client/credentials.go`, `internal/provider/credential_resource.go`; Test beside it

- [ ] **Step 1: Failing acceptance tests:** `_basic` (create, empty plan, rename keeps ID, import ignoring `data_wo_version`); `_secretNotInState` (the literal secret appears nowhere in raw state); `_versionBump` (data re-sent; checked by counting PATCH bodies containing `data` through a recording transport); `_renameDoesNotSendData`; `_invalidData` (error names the bad property); `_disappears`.
- [ ] **Step 2:** Implement. `data_wo` is write-only and read from config, never plan. `type` changes in place and sends the data along. `project_id` comes from the list endpoint and changes through transfer.
- [ ] **Step 3:** `task test` passes.

### Task 6: `n8n_folder`

**Files:** Create `internal/client/folders.go`, `internal/provider/folder_resource.go`; Test beside it

- [ ] **Step 1: Failing tests** against an `httptest` fake, because the local n8n is unregistered: create, rename, move parent, import by `project_id/folder_id`; deleting a folder that holds a workflow or sub-folder is an error and sends no DELETE; changing `project_id` is a plan-time error. Against the real local n8n: `TestAccFolder_unregistered` (error mentions the free Community registration).
- [ ] **Step 2:** Implement. **Step 3:** `task test` passes.
- [ ] **Step 4: Live check** on the owner's instance: create, rename and destroy one `tfacc-` folder; confirm the workflow and credential counts are the same before and after.

### Task 7: Docs, lint and CI

**Files:** Create `README.md`, `AGENTS.md`, `examples/**`, `docs/**` (generated), `.github/golangci.yml`, `.github/goreleaser.yml`, `.github/dependabot.yml`, `.github/workflows/{ci,release}.yml`, `.releaserc`

- [ ] **Step 1:** Examples for the provider and four resources, each valid under `terraform validate`.
- [ ] **Step 2:** `task generate-docs`; `docs/superpowers/` is still there afterwards.
- [ ] **Step 3:** `golangci-lint run --config .github/golangci.yml` reports nothing.
- [ ] **Step 4:** CI: lint, unit, acceptance matrix (n8n 3.7.6 and stable; Terraform 1.11 and latest; OpenTofu 1.11 and latest), docs up to date. Actions SHA-pinned, using the SHAs already in `terraform-provider-silo`. Release workflow as in `terraform-provider-silo`.
- [ ] **Step 5:** `goreleaser check` passes.
- [ ] **Step 6:** One fresh reviewer reads the whole diff; findings are fixed and tests re-run.
