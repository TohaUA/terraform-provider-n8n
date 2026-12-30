data "n8n_folders" "all" {
  project_id = data.n8n_workflow.report.project_id
}

data "n8n_workflow" "report" {
  name = "Daily report"
}
