package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// A url edit replaces a gateway. When it is the org default, made so in the
// dashboard, the plan stops instead of moving the default to the
// Willow-hosted gateway; with default = true the new gateway takes it.
func TestAccGatewayReplaceKeepsDefault(t *testing.T) {
	f := newFakeWillow(t)
	config := func(u, extra string) string {
		return providerBlock(f) + `
resource "willow_gateway" "a" {
  url = "` + u + `"
  ` + extra + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("https://a.acme.com", "")},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.defaultRun = f.gateways[len(f.gateways)-1]["id"].(string)
				},
				Config:      config("https://a2.acme.com", ""),
				ExpectError: regexp.MustCompile(`Replacing the default gateway`),
			},
			{
				Config: config("https://a2.acme.com", "default = true"),
				Check: func(s *terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					if id := s.RootModule().Resources["willow_gateway.a"].Primary.ID; f.defaultRun != id {
						return fmt.Errorf("default is %s, want the new gateway %s", f.defaultRun, id)
					}
					return nil
				},
			},
		},
	})
}

// A server pinned with gateway_id = willow_gateway.x.id isn't destroyed
// because its gateway's url changed; the plan stops and says how to move it.
func TestAccGatewayReplaceKeepsPinnedServer(t *testing.T) {
	f := newFakeWillow(t)
	config := func(u string) string {
		return providerBlock(f) + `
resource "willow_gateway" "a" {
  url = "` + u + `"
}

resource "willow_mcp_server" "s" {
  slug       = "s"
  name       = "S"
  status     = "active"
  config     = jsonencode({ url = "https://s.example.com/mcp" })
  gateway_id = willow_gateway.a.id
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("https://a.acme.com")},
			{
				Config:      config("https://a2.acme.com"),
				ExpectError: regexp.MustCompile(`Gateway not known until apply`),
			},
			{
				Config: config("https://a.acme.com"),
				Check: storedServer(f, "s", func(s map[string]any) error {
					if s["status"] != "active" {
						return fmt.Errorf("server is %v", s["status"])
					}
					return nil
				}),
			},
		},
	})
}
