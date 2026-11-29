terraform {
  required_providers {
    willow = {
      source = "registry.opentofu.org/withwillowai/willow"
    }
  }
}

# Token from Admin Settings > API Tokens, with the admin:write scope.
# Prefer WILLOW_API_TOKEN in the environment over committing it.
provider "willow" {
  host = "https://app.withwillow.ai" # or https://app.eu.withwillow.ai, or your self-hosted host
}
