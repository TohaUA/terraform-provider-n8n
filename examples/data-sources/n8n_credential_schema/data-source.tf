data "n8n_credential_schema" "basic" {
  type = "httpBasicAuth"
}

output "fields" {
  value = keys(jsondecode(data.n8n_credential_schema.basic.schema).properties)
}
