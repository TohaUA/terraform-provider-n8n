# Agents, Skills, AI Preferences and Settings Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add `n8n_agent`, `n8n_skill`, `n8n_ai_preference`, `n8n_otel_settings` and `n8n_rate_limit_settings`.

**Architecture:** One client file and one resource file per type. The agent reuses `internal/jsonsubset` and the publishing pattern of `workflow_resource.go`. The two settings resources adopt what exists and never delete.

**Tech Stack:** As in the foundation plan; no new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-30-n8n-provider-design.md`, build step 4.

## Global Constraints

- All global constraints of `2026-12-30-foundation-and-core-resources.md` apply.
- Each resource has tests for create, update, import, an empty second plan, and deletion outside Terraform (settings: change outside Terraform).
- An update never removes something added in n8n unless the plan showed it.
- Settings are instance-wide: their tests do not run in parallel and restore the previous values, also after a failure. They run only on the throwaway n8n.
- No test calls a real AI provider.

## Facts measured on n8n 3.7.6 (2026-12-30)

- **Agents.** Create returns 201 with `config`, `configHash`, `versionId`, `activeVersionId` and `projectId` (`project` is null). n8n adds `tools: []`, `skills: []`, `integrations: []` and a random `personalisation` to `config`. The top-level `name` wins over `config.name` on create; PUT takes the name from `config.name`. Names need not be unique. Unknown keys in `config` are dropped without an error.
- PUT needs `baseConfigHash`; without it 400, stale 409 `Agent config was changed elsewhere`. PUT on an archived agent works and leaves it archived. DELETE is 200 with a body, also for archived agents. Missing: 404 `Not Found`.
- Publish without a model is 422 `Agent configuration has errors that must be resolved before publishing`. `model: "openai/gpt-4o"` plus `credential: <id of an openAiApi credential with a fake key>` publishes at once. A later PUT leaves `activeVersionId` behind `versionId`. Publishing or unpublishing twice is 200. Unpublish sets `versionId` and `activeVersionId` to null.
- A skill is attached with `config.skills: [{"type":"skill","id":"skill_..."}]`.
- **Skills.** `name` is trimmed, `description` is not. Both and `instructions` must not be empty. References come back sorted by `path`; a path must be relative and inside the folder; binary content is base64 with `isBinary: true`. A name used twice in a scope is 409. PUT needs the whole skill with `skillHash`, stale is 409. Without a content change `latestVersion` stays. Changing `scope` and `projectId` moves the skill in place. Deleting a skill that an agent uses is 409 and names the agent.
- **AI preferences.** `content` is trimmed. The same text twice in a scope is 409. PUT for scope `user` must name `userId`, otherwise 400. Changing the scope moves the preference in place and keeps its ID. Scope `project` works for the personal project.
- **OpenTelemetry settings.** PUT replaces everything. Header values come back as a mask, names in the clear; `"x-test=1, y = 2"` becomes `x-test=<mask>,y=<mask>`. A header sent with the mask keeps its stored value. A header text without `=` is dropped silently. An empty endpoint is 400.
- **Rate limits.** Defaults: disabled, 1200/60, 600/60, 1000/60, 500/60. Enabled without any limit is 400. A window of 0 is 400. `envManagedFields` lists what environment variables fix.

## Review Focus

- Somebody adds a tool or a channel to an agent in the UI, and the configuration does not mention it (Task 1).
- A skill's instructions come from a file with a trailing newline or Windows line endings (Task 2).
- The OpenTelemetry endpoint changes but the headers version does not: the token must survive (Task 3).
- A rate limit so low that Terraform locks itself out (Task 3).
- A skill and the agent that uses it are destroyed together (Tasks 1 and 2).

---

### Task 1: `n8n_agent`

**Files:** Create `internal/client/agents.go`, `internal/provider/agent_resource.go`, `internal/provider/agent_config.go` and tests. Modify `internal/provider/provider.go`.

**Interfaces:**
- Consumes: `jsonsubset.Decode`, `jsonsubset.ContainsRounded`, `projectIDValidators()`, `idAttribute()`.
- Produces: `client.Agent`; `CreateAgent`, `GetAgent`, `UpdateAgent(ctx, id string, config map[string]any, baseHash string)`, `PublishAgent`, `UnpublishAgent`, `UnarchiveAgent`, `DeleteAgent`; `reconcileConfig(prior string, remote map[string]any) (string, error)`, `droppedKeys(configured, remote map[string]any) []string`.

- [ ] **Step 1:** Measure what is still open and add it to the facts: what PUT does with omitted `tools`, `skills`, `integrations` and `personalisation`; what the format of top-level `tools` is; whether deleting a published agent works.
- [ ] **Step 2:** Unit tests for `reconcileConfig` (defaults and `personalisation` added by n8n are no drift; a non-empty `tools`, `skills` or `integrations` that the configuration lacks is drift; changed instructions are drift; import keeps everything except a generated `personalisation`) and `droppedKeys` (`["nope", "a.b"]`).
- [ ] **Step 3:** Acceptance tests: `_basic` (create, update config, rename through `config.name`, import), `_published` (publish, change goes live, unpublish), `_publishUnconfigured` (n8n's message reaches the user), `_draftOnLive`, `_archived`, `_toolAddedInUI`, `_unknownKeyWarns` (unit), `_withSkill` (agent and skill created and destroyed together; needs Task 2, so use the client for the skill), `_createOnlyChanges` (`tools`, `available_in_mcp`, `project_id`: plan-time errors), `_conflict` (changed between read and write: an error, nothing overwritten), `_disappears`.
- [ ] **Step 4:** Implement. An update that does not mention `personalisation` keeps the one in n8n. `name` is computed from `config.name`, which is required.

### Task 2: `n8n_skill` and `n8n_ai_preference`

**Files:** Create `internal/client/skills.go`, `internal/client/ai_preferences.go`, `internal/provider/skill_resource.go`, `internal/provider/ai_preference_resource.go` and tests.

- [ ] **Step 1:** Skill tests: `_basic` (create, update, references added and removed, import), `_fileContent` (trailing newline, CRLF, Unicode: empty second plan), `_binaryReference`, `_move` (instance to project and back in place, same ID), `_nameTaken`, `_invalid` (project scope without `project_id`, instance scope with one, `../a`, blank name, over-long texts: plan-time errors), `_usedByAgent` (destroy error names the agent), `_synced` (a fake server returns `source: github`: a content change is a clear error and sends no PUT), `_conflict`, `_disappears`.
- [ ] **Step 2:** Implement. `references` is a map from path to an object with exactly one of `content` or `content_base64`. `project_id` belongs to scope `project` only and is required there.
- [ ] **Step 3:** Preference tests: `_basic` for each scope, `_move` (in place, same ID), `_duplicate`, `_invalid` (blank or padded content, over 2000 characters, `user_id` or `project_id` with the wrong scope), `_disappears`. Implement. `user_id` defaults to the key's owner.

### Task 3: `n8n_otel_settings` and `n8n_rate_limit_settings`

**Files:** Create `internal/client/settings.go`, `internal/provider/otel_settings_resource.go`, `internal/provider/rate_limit_settings_resource.go` and tests.

- [ ] **Step 1:** Tests for OpenTelemetry: `_basic` (adopt, change, import, destroy leaves the values), `_headersKeptWithoutVersionChange` (recording proxy: the PUT carries the mask, never the value), `_headersNotInState`, `_headerNamesDrift` (a header added or removed outside Terraform shows), `_changedOutside`, `_envManaged` (fake server), `_invalid` (malformed header text, endpoint without a scheme, sample rate 1.5: plan-time errors).
- [ ] **Step 2:** Tests for rate limits: `_basic`, `_enabledWithoutLimit` and zero window (plan-time errors), `_lowWriteLimitWarns` (unit), `_envManaged` (fake server: the error names the fields), `_changedOutside`. Use limits high enough not to disturb other tests.
- [ ] **Step 3:** Implement. Every setting is optional and computed: one that is not configured keeps its current value. The import ID is any text; the docs use `settings`. Destroy warns that the settings stay as they are.

### Task 4: Docs, review and checks

- [ ] **Step 1:** Examples, README table, generated docs.
- [ ] **Step 2:** Lint, unit tests with `-race`, full suite on Terraform and OpenTofu.
- [ ] **Step 3:** Live check on the owner's instance with one unpublished agent and one project skill, prefixed `tfacc-`. No settings and no preferences there.
- [ ] **Step 4:** Independent review, one fix pass with a failing test first for each fix.
- [ ] **Step 5:** Pull request; the owner merges.
