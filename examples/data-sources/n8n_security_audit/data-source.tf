data "n8n_security_audit" "credentials" {
  categories = ["credentials"]
}

output "findings" {
  value = keys(jsondecode(data.n8n_security_audit.credentials.report))
}
