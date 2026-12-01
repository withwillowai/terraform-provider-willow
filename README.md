# Terraform Provider for Willow

Manage a [Willow](https://withwillow.ai) organization as code: MCP servers, groups, toolkits, guards, gateways and background agents.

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
| `willow_toolkit` | |
| `willow_guard` | |
| `willow_gateway` | |
| `willow_background_agent` | |

Full reference: [docs/](docs/) or the [OpenTofu Registry](https://search.opentofu.org/provider/withwillowai/willow/latest).

## Working alongside the dashboard and Git sync

Every MCP server, group, toolkit and guard the provider writes is marked `managed_by = "terraform"`:

- The dashboard shows a **Terraform** badge on it. Edits made there are overwritten on the next `terraform apply`.
- Willow's GitHub/Bitbucket sync never pulls over it or deletes it. Pushing it to the repo as a read-only mirror still works.

So pick one owner per object. A common split is to let Terraform own MCP servers, groups and guards, and keep skills, commands and plugins in GitHub sync. Use the data sources to reference objects Terraform does not own. Your existing JSON files can stay the source of truth: `config = jsonencode(jsondecode(file("mcp/postgres.json")))`.

## Secrets

Header values and the OAuth client (`auth.client`) are write-only: Willow never returns them. Terraform keeps them in state (mark your variables `sensitive`) and detects added or removed headers, but not a value changed outside Terraform.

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
