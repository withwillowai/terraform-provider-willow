# A group provisioned from Okta through SCIM. Okta keeps owning the group and
# its members; Terraform only grants access.
data "willow_group" "sales" {
  name = "Okta: Sales"
}

resource "willow_group_mcp_server" "sales_github" {
  group_id      = data.willow_group.sales.id
  mcp_server_id = willow_mcp_server.github.id
}
