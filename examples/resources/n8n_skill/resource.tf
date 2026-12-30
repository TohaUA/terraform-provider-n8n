resource "n8n_skill" "support_replies" {
  name         = "Support replies"
  description  = "How to answer customers. Use it for every reply to a support ticket."
  instructions = file("${path.module}/support-replies/SKILL.md")
  scope        = "instance"

  references = {
    "docs/tone.md" = { content = file("${path.module}/support-replies/docs/tone.md") }
    "logo.png"     = { content_base64 = filebase64("${path.module}/support-replies/logo.png") }
  }
}

# A skill that only one project can use.
resource "n8n_skill" "invoices" {
  name         = "Invoices"
  description  = "How to read and check an invoice."
  instructions = "Compare the total with the sum of the lines. Report every difference."
  scope        = "project"
  project_id   = n8n_workflow.invoices.project_id
}
