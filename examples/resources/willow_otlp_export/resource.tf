resource "willow_otlp_export" "coralogix" {
  enabled  = true
  preset   = "coralogix"
  endpoint = "https://ingress.eu2.coralogix.com:443"
  api_key  = var.coralogix_send_key
  headers = {
    "CX-Application-Name" = "willow"
    "CX-Subsystem-Name"   = "agents"
  }
}
