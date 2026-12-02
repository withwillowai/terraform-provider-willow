resource "willow_ai_provider" "this" {
  type       = "anthropic"
  api_key    = var.anthropic_api_key
  fast_model = "claude-haiku-4-5"
  long_model = "claude-sonnet-4-5"
}
