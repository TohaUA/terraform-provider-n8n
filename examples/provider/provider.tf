terraform {
  required_providers {
    n8n = {
      source = "tohaua/n8n"
    }
  }
}

# The API key comes from the N8N_API_KEY environment variable.
provider "n8n" {
  base_url = "https://n8n.example.com"
}
