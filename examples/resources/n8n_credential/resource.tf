variable "orders_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "n8n_credential" "orders" {
  name = "Orders webhook"
  type = "httpBasicAuth"

  data_wo = jsonencode({
    user     = "orders"
    password = var.orders_password
  })

  # Raise this number after changing the password.
  data_wo_version = 1
}
