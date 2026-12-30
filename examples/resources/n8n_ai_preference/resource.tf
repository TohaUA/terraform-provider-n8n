resource "n8n_ai_preference" "language" {
  content = "Write all workflow names and sticky notes in English."
  scope   = "instance"
}

# For the owner of the API key.
resource "n8n_ai_preference" "mine" {
  content = "Prefer the HTTP Request node over community nodes."
  scope   = "user"
}

resource "n8n_ai_preference" "finance" {
  content    = "Round amounts to two decimal places."
  scope      = "project"
  project_id = "DrDt4CjHgZjPe1v6"
}
