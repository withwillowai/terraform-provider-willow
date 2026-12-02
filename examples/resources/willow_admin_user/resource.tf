resource "willow_admin_user" "secops" {
  name  = "Dana Cohen"
  email = "dana@acme.com"
  role  = "security"
}

resource "willow_admin_user" "auditor" {
  name        = "Sam Levi"
  email       = "sam@acme.com"
  role_id     = willow_admin_role.auditors.id
  send_invite = false
}
