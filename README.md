# Terraform Provider for Willow

Manage a [Willow](https://withwillow.ai) organization as code: MCP servers, groups, toolkits, guards, gateways, background agents, admins and admin roles, SSO, the AI provider, log providers and OTLP export.

```hcl
terraform {
  required_providers {
    willow = { source = "registry.opentofu.org/withwillowai/willow" }
  }
}

provider "willow" {} # WILLOW_API_TOKEN, and WILLOW_HOST for EU or self-hosted

resource "willow_mcp_server" "github" {
  slug   = "github"
  name   = "GitHub"
  config = jsonencode({ url = "https://api.githubcopilot.com/mcp/" })
}

resource "willow_group" "engineering" {
  name           = "Engineering"
  mcp_server_ids = [willow_mcp_server.github.id]
}
```

| Resource | Data source |
|----------|-------------|
| `willow_mcp_server` | `willow_mcp_server` |
| `willow_group` | `willow_group` |
| `willow_group_mcp_server` | |
| `willow_group_toolkit` | |
| `willow_toolkit` | |
| `willow_guard` | |
| `willow_gateway` | |
| `willow_background_agent` | |
| `willow_admin_user` | |
| `willow_admin_role` | |
| `willow_sso` | |
| `willow_ai_provider` | |
| `willow_log_providers` | |
| `willow_otlp_export` | |

The API token needs `admin:write`, plus `gateway:write` for `willow_gateway` and `identity:write` for `willow_admin_user`, `willow_admin_role` and `willow_sso`. `all` does not include `identity:write`, and only an admin who can manage admins, roles and organization settings can create a token with it.

`willow_sso`, `willow_ai_provider`, `willow_log_providers` and `willow_otlp_export` are organization-wide: there is one of each, `terraform destroy` resets it to Willow's default, and import takes any ID. Willow refuses to delete or demote the last owner.

Full reference: [docs/](docs/) or the [OpenTofu Registry](https://search.opentofu.org/provider/withwillowai/willow/latest).

## Working alongside the dashboard and Git sync

Every MCP server, group, toolkit and guard the provider writes is marked `managed_by = "terraform"`:

- The dashboard shows a **Terraform** badge on it. Edits made there are overwritten on the next `terraform apply`.
- Willow's GitHub/Bitbucket sync never pulls over it or deletes it. Pushing it to the repo as a read-only mirror still works.

So pick one owner per object. A common split is to let Terraform own MCP servers, groups and guards, and keep skills, commands and plugins in GitHub sync. Use the data sources to reference objects Terraform does not own. Your existing JSON files can stay the source of truth: `config = jsonencode(jsondecode(file("mcp/postgres.json")))`.

## Secrets

Header values, the OAuth client (`auth.client`) and the `api_key` of `willow_ai_provider` and `willow_otlp_export` are write-only: Willow never returns them. Terraform keeps them in state (mark your variables `sensitive`) and detects added or removed headers, but not a value changed outside Terraform.

## Using with AI agents

[`skills/willow`](skills/willow/SKILL.md) is an [Agent Skill](https://agentskills.io) that teaches an AI coding agent (Claude Code, Cursor, Codex and others) to manage Willow: when to use this provider, the Willow Admin MCP server or the REST API, which token scopes each change needs, and the Willow behaviors that are easy to get wrong. Add it to a repository:

```sh
mkdir -p .agents/skills/willow && curl -fsSL --remote-name-all --output-dir .agents/skills/willow \
  https://raw.githubusercontent.com/withwillowai/terraform-provider-willow/main/skills/willow/{SKILL.md,recipes.md}
```

Use `.claude/skills/willow` for Claude Code or `.cursor/skills/willow` for Cursor if your agent doesn't read `.agents/skills`.

## Development

```sh
make build    # go build
make test     # unit tests plus full resource lifecycles against an in-process fake Willow API
make docs     # regenerate docs/ from the schema and examples/
```

Try a local build against a real org with a [dev override](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers):

```hcl
# ~/.terraformrc
provider_installation {
  dev_overrides { "withwillowai/willow" = "/path/to/go/bin" }
  direct {}
}
```

then `make install` and run `terraform plan` (no `init` needed).

## Releasing

Push a `v*` tag. The release workflow builds with GoReleaser and signs the checksums with the GPG key in the `GPG_PRIVATE_KEY` / `PASSPHRASE` secrets. The OpenTofu Registry picks up new GitHub releases automatically.
