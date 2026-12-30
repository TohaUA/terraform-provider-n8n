resource "n8n_folder" "reports" {
  name = "Reports"
}

resource "n8n_folder" "daily" {
  name             = "Daily"
  parent_folder_id = n8n_folder.reports.id
}
