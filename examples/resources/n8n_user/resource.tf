resource "n8n_user" "alice" {
  email = "alice@example.com"

  # This project receives Alice's workflows and credentials when she is removed.
  # Here it is the project that holds another workflow.
  transfer_to_project_id = n8n_workflow.exported.project_id
}

# Chat users can only use the chat, not build workflows.
resource "n8n_user" "bob" {
  email = "bob@example.com"
  role  = "global:chatUser"
}
