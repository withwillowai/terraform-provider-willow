resource "willow_guard" "no_cloud_keys" {
  slug        = "no-cloud-keys"
  name        = "No cloud keys"
  description = "Redact AWS access keys from tool responses"
  action      = "redact"
  threshold   = 5

  checks = jsonencode([
    {
      id        = "aws-access-key"
      name      = "AWS access key"
      type      = "regex"
      certainty = 10
      config = {
        pattern     = "AKIA[0-9A-Z]{16}"
        replacement = "[REDACTED_AWS_KEY]"
      }
    }
  ])
}
