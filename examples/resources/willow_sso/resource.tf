resource "willow_admin_user" "break_glass" {
  name  = "IT Emergency"
  email = "it-emergency@acme.com"
  role  = "owner"
}

resource "willow_sso" "this" {
  type = "okta"
  oauth_config = jsonencode({
    clientId     = "0oa1b2c3d4"
    clientSecret = var.okta_client_secret
    issuer       = "https://acme.okta.com"
  })
  enforce_sso       = true
  break_glass_email = willow_admin_user.break_glass.email
}
