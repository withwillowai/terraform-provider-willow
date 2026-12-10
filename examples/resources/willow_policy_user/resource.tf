# Unmanaged MCP servers are blocked on the Policies page for a few groups.
# Terraform adds people one at a time, as they move to managed MCPs.
data "willow_policy" "block_unmanaged_mcp" {
  type          = "capability.mcp_server"
  audience_name = "Security, IT and Infra automation"
  target_kind   = "unmanaged"
  action        = "block"
}

resource "willow_policy_user" "migrated" {
  for_each = toset([
    "ada@example.com",
    "bob@example.com",
  ])

  policy_id = data.willow_policy.block_unmanaged_mcp.id
  email     = each.value
}
