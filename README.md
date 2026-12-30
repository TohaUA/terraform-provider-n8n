# Terraform provider for n8n

Manages a self-hosted [n8n](https://n8n.io) instance with Terraform or OpenTofu. It covers the
features of n8n's public API that need no paid licence.

This is an independent community project. It is not affiliated with n8n GmbH.

## Requirements

- n8n 3.7.6 or later, on SQLite or PostgreSQL
- Terraform 1.11 or later, or OpenTofu 1.11 or later

## Resources

| Resource | Manages |
| --- | --- |
| `n8n_workflow` | Workflows, from an exported file or written in HCL, including publishing and tags |
| `n8n_credential` | Credentials, with secret data that never reaches the state |
| `n8n_folder` | Folders (needs the free Community registration) |
| `n8n_tag` | Tags |
| `n8n_data_table` | Data tables and their columns |
| `n8n_data_table_row` | Single rows of a data table, for seed data and small lookup tables |
| `n8n_community_package` | Community packages, in an exact version |
| `n8n_user` | Users: invites members and chat users |
| `n8n_agent` | AI agents, including publishing |
| `n8n_skill` | Skills: instructions and files for agents |
| `n8n_ai_preference` | Instructions for n8n's AI features, per user, project or instance |
| `n8n_otel_settings` | OpenTelemetry settings of the instance |
| `n8n_rate_limit_settings` | Rate limits of the public API |

## Data sources

One object, by ID or name, and the list of all: `n8n_workflow(s)`, `n8n_credential(s)`,
`n8n_tag(s)`, `n8n_user(s)`, `n8n_folder(s)`, `n8n_data_table(s)`, `n8n_agent(s)` and
`n8n_skill(s)`.

| Data source | Reads |
| --- | --- |
| `n8n_data_table_rows` | Rows of a data table |
| `n8n_executions` | Executions, without the data of the runs |
| `n8n_credential_schema` | Fields of a credential type |
| `n8n_community_packages` | Installed community packages |
| `n8n_roles` | Roles and their permissions |
| `n8n_insights_summary` | Summary of production executions |
| `n8n_security_audit` | Report of n8n's security audit |

Out of scope: features that need a paid licence, such as variables, projects, SSO and source
control, and anything that n8n offers only through its private API.

## Usage

```hcl
terraform {
  required_providers {
    n8n = {
      source = "tohaua/n8n"
    }
  }
}

provider "n8n" {
  base_url = "https://n8n.example.com"
}

resource "n8n_workflow" "report" {
  name       = "Daily report"
  definition = file("daily-report.json")
  published  = true
}
```

OpenTofu looks in its own registry, where this provider is not listed yet. Write the source out in
full there: `registry.terraform.io/tohaua/n8n`.

Set the API key in `N8N_API_KEY`. Create it in n8n under **Settings > n8n API**.

## Development

See [AGENTS.md](AGENTS.md).

## Licence

[MPL-2.0](LICENSE)
