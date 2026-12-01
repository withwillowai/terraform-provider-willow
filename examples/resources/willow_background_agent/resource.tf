resource "willow_background_agent" "triage" {
  slug        = "issue-triage"
  name        = "Issue triage"
  description = "Labels and routes new GitHub issues every morning"
  owner_ids   = [var.platform_team_lead_id]

  platform_config = jsonencode({
    system_prompt = "You triage new GitHub issues: label them and assign an owner."
  })

  capabilities = jsonencode({
    tools = [{ integration_slug = willow_mcp_server.github.slug, enabled = true }]
  })

  triggers = jsonencode([{
    id       = "daily"
    type     = "scheduled"
    name     = "Every morning"
    message  = "Triage the issues opened since yesterday."
    schedule = { frequency = "daily", hour = 9, timezone = "Europe/London" }
  }])

  settings = jsonencode({
    budget = { period = "month", limit_usd = 100 }
  })
}

output "triage_agent_secret" {
  value     = willow_background_agent.triage.secret
  sensitive = true
}
