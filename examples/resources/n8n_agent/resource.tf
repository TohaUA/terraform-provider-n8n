# A live agent that uses a skill and calls a workflow as a tool.
resource "n8n_agent" "support" {
  published = true

  config = jsonencode({
    name         = "Support"
    description  = "Answers questions about orders."
    model        = "anthropic/claude-sonnet-4-5"
    credential   = n8n_credential.anthropic.id
    instructions = file("${path.module}/support.md")
    skills       = [{ type = "skill", id = n8n_skill.refunds.id }]
    tools = [
      {
        type       = "workflow"
        workflowId = n8n_workflow.find_order.id
        workflow   = n8n_workflow.find_order.name
      },
    ]
  })
}

# A draft without a model, which cannot be published yet. It has a custom tool,
# which can only be given when the agent is created.
resource "n8n_agent" "draft" {
  config = jsonencode({
    name         = "Calculator"
    model        = ""
    instructions = "Add numbers with the add tool."
    tools        = [{ type = "custom", id = "add" }]
  })

  tools = jsonencode({
    add = {
      code       = file("${path.module}/add.ts")
      descriptor = { name = "add", description = "Adds two numbers." }
    }
  })
}
