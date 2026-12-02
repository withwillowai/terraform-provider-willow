resource "willow_log_providers" "this" {
  transports = jsonencode([
    {
      type  = "splunk"
      host  = "splunk.acme.com"
      port  = 8088
      index = "willow"
      token = var.splunk_hec_token
    },
    {
      type   = "webhook"
      url    = "https://siem.acme.com/willow"
      events = ["tool_calls", "admin_actions"]
    },
  ])
}
