data "n8n_credentials" "all" {}

output "slack_credentials" {
  value = [for c in data.n8n_credentials.all.credentials : c.name if c.type == "slackApi"]
}
