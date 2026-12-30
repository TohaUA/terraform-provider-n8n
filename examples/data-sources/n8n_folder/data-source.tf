data "n8n_folder" "reports" {
  project_id = data.n8n_workflow.report.project_id
  name       = "Reports"
}

data "n8n_workflow" "report" {
  name = "Daily report"
}
