resource "willow_toolkit" "triage" {
  slug        = "triage"
  name        = "Issue triage"
  description = "Read and file issues across GitHub and Jira"
  status      = "active"

  tools = jsonencode({
    (willow_mcp_server.github.id) = ["list_issues", "create_issue", "add_issue_comment"]
    (willow_mcp_server.jira.id)   = "all"
  })
}
