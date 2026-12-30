data "n8n_executions" "failed" {
  status = "error"
  limit  = 20
}
