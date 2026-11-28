# A remote MCP server users sign in to with OAuth.
resource "willow_mcp_server" "github" {
  slug        = "github"
  name        = "GitHub"
  description = "Issues, pull requests and code search"
  config      = jsonencode({ url = "https://api.githubcopilot.com/mcp/" })

  auth = {
    type      = "proxy-oauth"
    client_id = var.github_client_id
    auth_url  = "https://github.com/login/oauth/authorize"
    token_url = "https://github.com/login/oauth/access_token"
    client    = jsonencode({ client_secret = var.github_client_secret })
  }
}

# A stdio server kept in an existing mcp.json file, so the JSON stays the
# source of truth and Terraform applies it.
resource "willow_mcp_server" "postgres" {
  slug   = "postgres"
  name   = "Postgres (read-only)"
  config = jsonencode(jsondecode(file("${path.module}/mcp/postgres.json")))

  headers = {
    Authorization = "Bearer ${var.postgres_mcp_token}"
  }
  timeout_ms = 120000
}
