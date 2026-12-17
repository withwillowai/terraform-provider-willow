# A remote MCP server users sign in to with OAuth. A new server is a draft
# unless status says active.
resource "willow_mcp_server" "github" {
  slug        = "github"
  name        = "GitHub"
  description = "Issues, pull requests and code search"
  status      = "active"
  config      = jsonencode({ url = "https://api.githubcopilot.com/mcp/" })

  auth = {
    type      = "proxy-oauth"
    client_id = var.github_client_id
    auth_url  = "https://github.com/login/oauth/authorize"
    token_url = "https://github.com/login/oauth/access_token"
    client    = jsonencode({ client_secret = var.github_client_secret })
  }
}

# A server on a run gateway you host (hybrid), with OAuth handled on that
# gateway so tokens never leave your network. The gateway is set on create:
# changing gateway_id replaces the server.
resource "willow_mcp_server" "snowflake" {
  slug   = "snowflake"
  name   = "Snowflake"
  config = jsonencode({ url = var.snowflake_mcp_url })

  auth = {
    type      = "proxy-oauth"
    client_id = var.snowflake_client_id
    auth_url  = "https://acme.snowflakecomputing.com/oauth/authorize"
    token_url = "https://acme.snowflakecomputing.com/oauth/token-request"
    scopes    = ["session:role:ANALYST", "refresh_token"]
    client    = jsonencode({ client_secret = var.snowflake_client_secret })
  }

  gateway_id       = willow_gateway.prod.id
  oauth_on_gateway = true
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

# A built-in connector server added in the dashboard (here Kubernetes), now
# managed here through an import. To create one instead, set connector (such
# as connector = "kubernetes") and drop the import block.
# The org-shared key is write-only, so it can come from wherever you keep
# secrets: a Kubernetes secret as below, AWS Secrets Manager
# (aws_secretsmanager_secret_version), Vault (vault_kv_secret_v2) or a
# sensitive variable.
data "kubernetes_secret_v1" "k8s_mcp" {
  metadata {
    name      = "willow-kubernetes-mcp"
    namespace = "terraform"
  }
}

resource "willow_mcp_server" "kubernetes" {
  slug = "kubernetes"
  name = "Kubernetes"

  settings = {
    clusterUrl = data.aws_eks_cluster.prod.endpoint
    ca         = base64decode(data.aws_eks_cluster.prod.certificate_authority[0].data)
  }

  auth = {
    type    = "apiKey"
    api_key = data.kubernetes_secret_v1.k8s_mcp.data["api-key"]
  }
}

import {
  to = willow_mcp_server.kubernetes
  id = "kubernetes"
}
