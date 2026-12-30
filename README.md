# Terraform provider for n8n

Manages a self-hosted [n8n](https://n8n.io) instance with Terraform or OpenTofu. It covers the
features of n8n's public API that need no paid licence.

This is an independent community project. It is not affiliated with n8n GmbH.

## Requirements

- n8n 3.7.6 or later
- Terraform 1.11 or later, or OpenTofu 1.11 or later

## Resources

| Resource | Manages |
| --- | --- |
| `n8n_workflow` | Workflows, from an exported file or written in HCL, including publishing and tags |
| `n8n_credential` | Credentials, with secret data that never reaches the state |
| `n8n_folder` | Folders (needs the free Community registration) |
| `n8n_tag` | Tags |

Data tables, community packages, users, agents, skills, settings and data sources are planned.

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

Set the API key in `N8N_API_KEY`. Create it in n8n under **Settings > n8n API**.

## Development

See [AGENTS.md](AGENTS.md).

## Licence

[MPL-2.0](LICENSE)
