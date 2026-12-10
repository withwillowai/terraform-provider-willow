data "willow_policy" "block_unmanaged_mcp" {
  type          = "capability.mcp_server"
  audience_name = "Security, IT and Infra automation"
  target_kind   = "unmanaged"
}
