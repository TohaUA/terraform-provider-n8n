variable "collector_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

# Use this resource once per n8n instance.
resource "n8n_otel_settings" "this" {
  enabled               = true
  exporter_endpoint     = "https://otel.example.com:4318"
  exporter_service_name = "n8n-production"
  traces_sample_rate    = 0.25

  exporter_headers_wo = "authorization=Bearer ${var.collector_token},x-tenant=acme"

  # Raise this number after changing the token.
  exporter_headers_wo_version = 1
}
