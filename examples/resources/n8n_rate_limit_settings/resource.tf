# Use this resource once per n8n instance.
resource "n8n_rate_limit_settings" "this" {
  enabled = true

  # All endpoints together, per API key. Terraform's own requests count too.
  global_read_limit           = 1200
  global_read_window_seconds  = 60
  global_write_limit          = 600
  global_write_window_seconds = 60

  # One endpoint, per API key. The windows that are left out keep their value.
  endpoint_read_limit  = 1000
  endpoint_write_limit = 0 # no limit
}
