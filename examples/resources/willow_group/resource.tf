resource "willow_group" "engineering" {
  name = "Engineering"

  # Authoritative: anything added to the group in the dashboard is removed on
  # the next apply. Leave these out to manage access in the dashboard.
  mcp_server_ids = [
    willow_mcp_server.github.id,
    data.willow_mcp_server.slack.id,
  ]
  toolkit_ids = [willow_toolkit.triage.id]

  show_draft_mcps = false
}

# A server someone set up in the dashboard, referenced without taking it over.
data "willow_mcp_server" "slack" {
  slug = "slack"
}
