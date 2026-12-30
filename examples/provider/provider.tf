terraform {
  required_providers {
    # OpenTofu needs the full address: registry.terraform.io/tohaua/n8n
    n8n = {
      source = "tohaua/n8n"
    }
  }
}

# The API key comes from the N8N_API_KEY environment variable.
provider "n8n" {
  base_url = "https://n8n.example.com"
}
