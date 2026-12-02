resource "willow_admin_role" "auditors" {
  name        = "Auditors"
  description = "Read-only access to logs and audit history"
  scopes      = ["monitor:read", "audit:read", "users:read"]
}
