---
name: willow
description: >-
  Manages a Willow (withwillow.ai) organization: MCP servers, groups, toolkits,
  guards, gateways and Willow Tunnels, background agents, admins and admin
  roles, SSO, the AI provider and log export. Works through the Willow
  Terraform/OpenTofu provider (withwillowai/willow), Terragrunt, the Willow
  Admin MCP server or the Willow Admin REST API. Use when the user asks to add,
  change, remove or look up anything in Willow, or mentions withwillowai/willow,
  wxt_ API tokens, Willow tunnels or Willow gateways.
---

# Managing Willow

Willow is an MCP gateway: admins add MCP servers, decide which groups can use them, and set guards, SSO and logging. This skill is about changing that configuration. Follow it before writing Willow Terraform, calling the Willow API or using the Willow Admin MCP tools.

## 1. Pick the path

| Situation | Use |
|---|---|
| The repo has `.tf` files or `terragrunt.hcl`, or the user wants the change reviewed and repeatable | **Terraform** with the `withwillowai/willow` provider |
| A one-off change or question in chat, and the Willow Admin MCP server is connected | **Willow Admin MCP** tools |
| A script, CI job or language without Terraform | **Willow Admin REST API** |
| A one-off change the Willow Admin MCP can't make (gateways, admins, SSO, settings) and no Terraform in the repo | **REST API** with the user's token, or point the user to the matching dashboard page |

Don't mix paths for the same object: something Terraform manages is overwritten on the next `terraform apply` if it is changed another way. Objects Terraform manages show a **Terraform** badge in the dashboard and `managed_by: "terraform"` in the API.

What each path covers:

| Area | Terraform | Willow Admin MCP | REST API |
|---|---|---|---|
| MCP servers, groups, toolkits, guards, background agents | ✅ | ✅ | ✅ |
| Gateways and Willow Tunnels (hybrid) | ✅ `willow_gateway` | ❌ | ✅ |
| Admins, admin roles, SSO | ✅ | ❌ | ✅ |
| AI provider, log providers, OTLP export | ✅ | ❌ | ✅ |
| Users, skills, commands, plugins, audit logs, analytics, Radar, discovery | ❌ | ✅ | ✅ |

If the user asks for something on a path that can't do it, say so and use a path that can.

## 2. Look things up instead of guessing

Willow's attribute names, endpoints and enums are not common knowledge. Never invent them.

- **Willow Docs MCP server** `https://docs.withwillow.ai/mcp` (public, no key): call `search_docs`, then `get_doc` on the best result. Ask the user to add it if it isn't connected.
- **Provider reference**: [OpenTofu Registry](https://search.opentofu.org/provider/withwillowai/willow/latest), or `docs/resources/<name>.md` in [terraform-provider-willow](https://github.com/withwillowai/terraform-provider-willow).
- **REST API**: [OpenAPI spec](https://docs.withwillow.ai/openapi/admin-api.yaml) and the [API reference](https://docs.withwillow.ai/api/willow-api).
- **Terraform guide**: [Manage Willow with Terraform](https://docs.withwillow.ai/docs/developers/terraform).

## 3. Tokens and hosts

Terraform and the REST API use an API token (`wxt_...`) from **Admin Settings** > **API Tokens**. A token belongs to one organization and can hold several scopes. If environments are separate Willow organizations, use one token for each. Never print a token, write it into a file in the repo or put it in Terraform code; read it from `WILLOW_API_TOKEN` or a secret manager.

| Needed for | Scope |
|---|---|
| MCP servers, groups, toolkits, guards, background agents, AI provider, log providers, OTLP export | `admin:write` |
| Gateways and tunnels | `gateway:write` |
| Admins, admin roles, SSO | `identity:write`. **`all` does not include it**: select it explicitly. Only an admin who can manage admins, roles and organization settings can create such a token. |

Hosts: `https://app.withwillow.ai` (US, default), `https://app.eu.withwillow.ai` (EU), or the customer's own admin hostname when self-hosted (`WILLOW_HOST` / provider `host`).

The Willow Admin MCP server uses the caller's own admin permissions instead of scopes, and is added under **Build** > **MCP Servers** > **Add MCP Server** > **Willow Admin**. Its delete tools are off by default; an admin turns them on in that server's tool list in the dashboard.

## 4. Willow rules that are easy to get wrong

- **Provider source.** With the Terraform CLI write the full address `registry.opentofu.org/withwillowai/willow`; plain `withwillowai/willow` only resolves in OpenTofu.
- **Settings are singletons.** `willow_sso`, `willow_ai_provider`, `willow_log_providers` and `willow_otlp_export` each represent the organization's only copy of that setting. Applying one takes over the current value; `terraform destroy` resets it to Willow's default. Import the existing setting first if the user wants to keep it.
- **Secrets are write-only.** Willow never returns API keys, client secrets, header values or log transport tokens. After an import, the first apply rewrites them from the configuration.
- **Tunnel secret appears once.** `willow_gateway.auth_secret` is returned only on create. Wire it into the run service's `webrix-secrets` Kubernetes secret (`AUTH_SECRET`) in the same configuration, so nobody copies it by hand. It is also stored in Terraform state, like every secret here, so the state must be remote and encrypted. If `webrix-secrets` already exists, import it and keep its other keys; restart the run pods after the secret changes. After an import of the gateway the secret is null. For a new secret, use **Rotate Secret** in Admin Settings > Gateways: it keeps the gateway and its URL, but Terraform state keeps the old value, so a Kubernetes secret wired to `auth_secret` must be set from the new one instead. `terraform apply -replace` replaces the gateway (for a tunnel, with a new URL): set `default = true` first if it is the organization default, which the plan can't check for a tunnel. The plan stops if a `willow_mcp_server` names the gateway.
- **Group lists are authoritative.** `mcp_server_ids` and `toolkit_ids` on `willow_group` replace what the dashboard set. Leave them out to manage access in the dashboard. Reference servers Terraform doesn't own with the `willow_mcp_server` / `willow_group` data sources.
- **Never declare a SCIM group as `willow_group`.** It already exists and the identity provider owns it. Look it up with `data "willow_group"` and grant access with `willow_group_mcp_server` / `willow_group_toolkit`, which add one link each and leave the rest of the group alone.
- **Publishing needs permission.** Creating an active MCP server or toolkit needs the publish permission; without it the object is saved as a draft.
- **Admin role scopes** come from a fixed list (such as `audit:read`, `monitor:read`, `users:read`). Look up the list in the Willow docs page "Roles" before writing a custom role. Built-in roles: `owner` (everything), `security` (guards, monitoring, audit, publishing), `it` (integrations, toolkits, skills, users), `readonly`.
- **Enforcing SSO can lock admins out.** It applies to admin sign-in to the Willow console. Test the identity provider with `enforce_sso = false` first. Willow refuses to delete or demote the last owner.
- **The default gateway** moves by setting `default = true` on another gateway, never by setting `false`. Make a gateway the default only once its run service is healthy, because that switches users' traffic.
- **Some changes replace the object.** A new `slug` on an MCP server or background agent, or a new `email` on an admin, deletes and recreates it: users reconnect to the server, the agent gets a new secret, the admin is invited again. Warn before applying.

## 5. Workflow

1. Pick the path (section 1) and confirm the organization and host.
2. Look up the exact attributes or endpoint (section 2).
3. Write the change. For Terraform, run `terraform plan` and show the user the plan before `apply`; call out anything that is replaced or destroyed and any setting resource that takes over an existing value.
4. After applying, read the object back (the plan is empty, or a GET returns it) and tell the user where to see it in the dashboard.

For worked examples (remote and stdio MCP servers, group access, Willow Tunnel with Kubernetes, admins and roles, SSO, AI provider, log export, import, Terragrunt, REST and MCP calls), see [recipes.md](recipes.md).
