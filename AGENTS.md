# Repository guidelines

Terraform provider for the licence-free part of n8n's public API, built on
terraform-plugin-framework (protocol 6). The design is in `docs/superpowers/specs/`.

## Layout

| Path | Contents |
| --- | --- |
| `internal/client/` | HTTP client, one file per API area. Knows nothing about Terraform. |
| `internal/provider/` | Provider and resources, one file per type, with its test beside it. |
| `internal/jsonsubset/` | JSON comparison that tolerates fields added by the server. |
| `tests/bootstrap-n8n.sh` | Creates the owner and API key on a throwaway n8n. |
| `examples/` | Examples, copied into the docs. |
| `docs/` | Generated. Only `docs/superpowers/` is written by hand. |

## Commands

| Command | Does |
| --- | --- |
| `task test-unit` | Tests that need no n8n |
| `task test` | All tests against a throwaway n8n in Docker |
| `task test -- -run TestAccTag` | Some of them |
| `task lint` | Linters |
| `task generate-docs` | Regenerates `docs/` |

To test on PostgreSQL, set `COMPOSE_FILE=docker-compose.yml:docker-compose.postgres.yml` after
`task n8n-down`. CI tests both databases.

To test with OpenTofu, set `TF_ACC_TERRAFORM_PATH=$(which tofu)` and
`TF_ACC_PROVIDER_HOST=registry.opentofu.org`.

## Rules

- Never delete or replace user data as a side effect. If n8n cannot change something in
  place, raise a plan-time error that explains it.
- A second plan after apply must be empty. Every resource has a test for that.
- Report API failures through `addAPIError`. Never log request bodies, responses or the API key.
- Secrets are write-only attributes with a version number beside them.
- Only call endpoints that work without a paid licence.
- Check n8n's behaviour against a real instance before relying on it. The API spec leaves
  things out, for example that a live workflow cannot be deleted.
- Tests assert literals and use `randName()`. Tag names are limited to 24 characters.
- Comments explain why, never what.
- Never run the acceptance tests against an instance that matters.
