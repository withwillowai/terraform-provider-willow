# Willow recipes

Worked examples for the common requests. Check attribute details against the provider reference or the Willow Docs MCP server before relying on anything not shown here.

## Contents

- [Provider setup](#provider-setup)
- [Terragrunt](#terragrunt)
- [Add a remote MCP server](#add-a-remote-mcp-server)
- [Add a stdio MCP server from an mcp.json file](#add-a-stdio-mcp-server-from-an-mcpjson-file)
- [Give a group access](#give-a-group-access)
- [Restrict tools with a toolkit](#restrict-tools-with-a-toolkit)
- [Redact secrets with a guard](#redact-secrets-with-a-guard)
- [Create a Willow Tunnel for a hybrid deployment](#create-a-willow-tunnel-for-a-hybrid-deployment)
- [Add admins and a custom role](#add-admins-and-a-custom-role)
- [Configure SSO](#configure-sso)
- [Bring your own AI provider](#bring-your-own-ai-provider)
- [Export logs](#export-logs)
- [Import what was built in the dashboard](#import-what-was-built-in-the-dashboard)
- [REST API](#rest-api)
- [Willow Admin MCP](#willow-admin-mcp)

## Provider setup

```hcl
terraform {
  required_providers {
    willow = {
      source  = "registry.opentofu.org/withwillowai/willow"
      version = "~> 0.2"
    }
  }
}

# Reads WILLOW_API_TOKEN and, outside the US region, WILLOW_HOST.
provider "willow" {}
```

## Terragrunt

Generate the provider block once in the root `terragrunt.hcl`, and give each environment its own token (one token = one Willow organization):

```hcl
# root terragrunt.hcl
generate "willow_provider" {
  path      = "willow_provider.tf"
  if_exists = "overwrite_terragrunt"
  contents  = <<-EOF
    terraform {
      required_providers {
        willow = {
          source  = "registry.opentofu.org/withwillowai/willow"
          version = "~> 0.2"
        }
      }
    }
    provider "willow" {}
  EOF
}
```

```hcl
# prod/terragrunt.hcl
include "root" { path = find_in_parent_folders() }

terraform {
  extra_arguments "willow" {
    commands = get_terraform_commands_that_need_vars()
    env_vars = {
      WILLOW_HOST = "https://app.withwillow.ai"
      # WILLOW_API_TOKEN comes from the environment or CI secret store.
    }
  }
}
```

## Add a remote MCP server

```hcl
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
```

`auth.type` is `none`, `proxy-passthrough`, `proxy-api-key` or `proxy-oauth`. A server with no `auth` block needs no sign-in. Leave `status` out to publish it (`active`), or set `status = "draft"` to test first.

`auth.scopes` sets the OAuth scopes of a `proxy-oauth` server. Left out, the server keeps the scopes it has, including ones set in the dashboard; `scopes = []` clears them.

To run the server on a gateway you host (hybrid), set `gateway_id = willow_gateway.prod.id`, and `oauth_on_gateway = true` to handle its OAuth sign-in there instead of in Willow's cloud. Set the gateway when the server is created: its secrets are encrypted for that gateway, so moving it to another gateway replaces the server and users connect again. Naming the gateway it already runs on, such as the default, changes it in place. Left out, both keep what the server already has.

## Manage a built-in connector server (Kubernetes, ...)

Set `connector` to create a built-in connector server, or leave it out and import one added in the dashboard (the `import` block below). Leave `config` out, set its settings, and use `auth.type = "apiKey"` when it uses one org-shared key. `api_key` is write-only, so take it from your secret store:

```hcl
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
```

Leaving `api_key` out keeps the key stored in Willow. A key changed in the dashboard doesn't show in a plan.

## Add a stdio MCP server from an mcp.json file

Keep the JSON file as the source of truth:

```hcl
resource "willow_mcp_server" "postgres" {
  slug   = "postgres"
  name   = "Postgres (read-only)"
  config = jsonencode(jsondecode(file("${path.module}/mcp/postgres.json")))

  headers    = { Authorization = "Bearer ${var.postgres_mcp_token}" }
  timeout_ms = 120000
}
```

## Give a group access

```hcl
data "willow_mcp_server" "slack" { slug = "slack" }   # managed in the dashboard

resource "willow_group" "engineering" {
  name           = "Engineering"
  mcp_server_ids = [willow_mcp_server.github.id, data.willow_mcp_server.slack.id]
  toolkit_ids    = [willow_toolkit.triage.id]
}
```

The lists are authoritative.

For a group provisioned by SCIM (Okta, Azure AD), don't declare a `willow_group`: it already exists and the identity provider owns it. Look it up and grant access one server or toolkit at a time. Each link leaves the group's other access alone, and destroying it only takes that access away:

```hcl
data "willow_group" "sales" { name = "Okta: Sales" }

resource "willow_group_mcp_server" "sales_github" {
  group_id      = data.willow_group.sales.id
  mcp_server_id = willow_mcp_server.github.id
}

resource "willow_group_toolkit" "sales_triage" {
  group_id   = data.willow_group.sales.id
  toolkit_id = willow_toolkit.triage.id
}
```

Use either these link resources or the lists on `willow_group` for a given group, not both.

## Restrict tools with a toolkit

```hcl
resource "willow_toolkit" "triage" {
  slug = "triage"
  name = "Issue triage"
  tools = jsonencode({
    (willow_mcp_server.github.id) = ["list_issues", "create_issue"]
    (willow_mcp_server.jira.id)   = "all"
  })
}
```

Tool names must match the server's tools; list them first (Willow Admin MCP `List MCP Server Tools`, or the dashboard).

## Redact secrets with a guard

```hcl
resource "willow_guard" "no_cloud_keys" {
  slug      = "no-cloud-keys"
  name      = "No cloud keys"
  action    = "redact"            # redact, warn, warn_user or block
  threshold = 5
  checks = jsonencode([{
    id        = "aws-access-key"
    name      = "AWS access key"
    type      = "regex"
    certainty = 10
    config    = { pattern = "AKIA[0-9A-Z]{16}", replacement = "[REDACTED_AWS_KEY]" }
  }])
}
```

## Create a Willow Tunnel for a hybrid deployment

Needs `gateway:write`. The run service dials out, so it needs no inbound access. Pass the secret straight to Kubernetes so nobody copies it by hand (it is still in Terraform state, so keep state encrypted):

```hcl
resource "willow_gateway" "prod" {
  tunnel = true
  label  = "Production"
  # default = true   # only once the run service is installed and healthy
}

resource "kubernetes_secret_v1" "webrix" {
  metadata {
    name      = "webrix-secrets"
    namespace = "willow"
  }
  data = { AUTH_SECRET = willow_gateway.prod.auth_secret }
}
```

If `webrix-secrets` already exists, import it first (`terraform import kubernetes_secret_v1.webrix willow/webrix-secrets`) and keep its other keys in `data`. Restart the run pods after the secret changes.

For a run service at your own URL, use `url = "https://mcp.example.com"` instead of `tunnel`. Full walkthrough: Willow docs, "Hybrid deployment".

## Add admins and a custom role

Needs `identity:write`. `name` and `email` are required on an admin; ask for the name if the user only gave an email.

```hcl
resource "willow_admin_role" "auditors" {
  name   = "Auditors"
  scopes = ["monitor:read", "audit:read", "users:read"]
}

resource "willow_admin_user" "sam" {
  name    = "Sam Levi"
  email   = "sam@acme.com"
  role_id = willow_admin_role.auditors.id   # or role = "owner" | "security" | "it" | "readonly"
}
```

A new admin gets an invitation email unless `send_invite = false`.

## Configure SSO

Needs `identity:write`. Apply with `enforce_sso = false`, have an admin sign in through the identity provider, then enforce:

```hcl
resource "willow_sso" "this" {
  type = "okta"   # google, auth0, okta, azure, keycloak, jumpcloud, adfs, onelogin, github, saml
  oauth_config = jsonencode({
    clientId     = "0oa1b2c3d4"
    clientSecret = var.okta_client_secret
    issuer       = "https://acme.okta.com"
  })
  enforce_sso = false
}
```

`oauth_config` takes the fields of **Admin Settings** > **Authentication** for that provider. Destroying the resource returns to Willow's built-in sign-in.

## Bring your own AI provider

```hcl
resource "willow_ai_provider" "this" {
  type       = "anthropic"   # default, openai, anthropic, google or custom (with base_url)
  api_key    = var.anthropic_api_key
  fast_model = "claude-haiku-4-5"
  long_model = "claude-sonnet-4-5"
}
```

## Export logs

```hcl
resource "willow_log_providers" "this" {
  transports = jsonencode([
    { type = "splunk", host = "splunk.acme.com", port = 8088, index = "willow", token = var.splunk_hec_token },
    { type = "webhook", url = "https://siem.acme.com/willow", events = ["tool_calls", "admin_actions"] },
  ])
}

resource "willow_otlp_export" "coralogix" {
  enabled  = true
  preset   = "coralogix"
  endpoint = "https://ingress.eu2.coralogix.com:443"
  api_key  = var.coralogix_send_key
}
```

`transports` replaces the whole list. Other transport types: loki, coralogix, artemis, crowdstrike, s3, panther, google-secops, microsoft-sentinel, qradar.

## Import what was built in the dashboard

```sh
terraform import willow_mcp_server.github github          # slug
terraform import willow_group.engineering Engineering     # name or ID
terraform import willow_group_mcp_server.sales_github <group-id>/<mcp-server-id>
terraform import willow_toolkit.triage triage             # slug or ID
terraform import willow_guard.no_cloud_keys no-cloud-keys # slug
terraform import willow_gateway.prod <gateway-id>
terraform import willow_background_agent.triage issue-triage
terraform import willow_admin_user.sam sam@acme.com       # email or ID
terraform import willow_admin_role.auditors <role-id>
terraform import willow_sso.this sso                      # settings: any ID
```

Then run `terraform plan` and copy values into the configuration until the plan only shows write-only secrets; one apply writes those.

## REST API

All calls send `Authorization: Bearer $WILLOW_API_TOKEN` to the admin host. Responses wrap results in `data`.

```sh
H=https://app.withwillow.ai

# List MCP servers
curl -s -H "Authorization: Bearer $WILLOW_API_TOKEN" "$H/api/mcp-servers"

# Create a remote MCP server without sign-in (mcp_proxy is a JSON string)
curl -s -X POST -H "Authorization: Bearer $WILLOW_API_TOKEN" -H "Content-Type: application/json" \
  "$H/api/mcp-servers" \
  -d '{"name":"DeepWiki","slug":"deepwiki","mcp_proxy":"{\"url\":\"https://mcp.deepwiki.com/mcp\"}","auth_settings":{"authType":"none"}}'

# Create a Willow Tunnel (gateway:write). data.auth_secret is returned only here: store it right away
curl -s -X POST -H "Authorization: Bearer $WILLOW_API_TOKEN" -H "Content-Type: application/json" \
  "$H/api/admin/gateway" -d '{"tunnel":true,"label":"Production"}'
```

Other endpoints: `/api/groups`, `/api/toolkits`, `/api/guards`, `/api/background-agents`, `/api/admin/admin-users`, `/api/org-roles`, `/api/admin/settings/auth`, `/api/admin/settings/ai`, `/api/admin/settings/log-providers`, `/api/admin/settings/otlp-export`. Look up request bodies in the OpenAPI spec.

## Willow Admin MCP

When the Willow Admin MCP server is connected, call its tools directly. Read before you write: `List MCP Servers` (with `search`), then `Create MCP Server` or `Update MCP Server`; `List Groups`, then `Add Integrations to Group` to give access (it adds servers by slug and leaves the group's other servers alone). Read each tool's input schema rather than guessing fields. Delete tools are off by default; if one is missing, tell the user an admin must enable it rather than working around it.
