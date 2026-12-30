# A workflow exported from the n8n editor.
resource "n8n_workflow" "exported" {
  name       = "Daily report"
  definition = file("${path.module}/daily-report.json")
  published  = true
}

# A workflow written in Terraform, with a credential and a tag.
resource "n8n_workflow" "webhook" {
  name    = "Order webhook"
  tag_ids = [n8n_tag.production.id]

  definition = jsonencode({
    nodes = [
      {
        name        = "Webhook"
        type        = "n8n-nodes-base.webhook"
        typeVersion = 2
        position    = [0, 0]
        parameters = {
          path           = "orders"
          httpMethod     = "POST"
          authentication = "basicAuth"
        }
        credentials = {
          httpBasicAuth = {
            id   = n8n_credential.orders.id
            name = n8n_credential.orders.name
          }
        }
      },
    ]
    connections = {}
    settings    = { timezone = "Europe/Kyiv" }
  })
}
