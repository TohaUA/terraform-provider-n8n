data "n8n_insights_summary" "week" {}

output "failure_rate" {
  value = data.n8n_insights_summary.week.failure_rate.value
}
