# A Willow Tunnel: your run service dials out to Willow, so it needs no
# inbound access. Feed the secret straight into the run deployment.
resource "willow_gateway" "prod" {
  tunnel  = true
  label   = "Production"
  default = true
}

resource "kubernetes_secret_v1" "webrix" {
  metadata {
    name      = "webrix-secrets"
    namespace = "willow"
  }
  data = {
    AUTH_SECRET = willow_gateway.prod.auth_secret
  }
}

# A run service you host at a public URL.
resource "willow_gateway" "edge" {
  url   = "https://mcp.example.com"
  label = "Edge"
}
