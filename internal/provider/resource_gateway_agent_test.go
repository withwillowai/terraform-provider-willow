package provider

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const gatewaysConfig = `
resource "willow_gateway" "tunnel" {
  tunnel  = true
  label   = %[1]q
  %[2]s
}

resource "willow_gateway" "edge" {
  url      = "https://run.acme.com/"
  isolated = true
  %[3]s
}
`

func TestAccGateways(t *testing.T) {
	f := newFakeWillow(t)
	defaultIs := func(name string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			id := s.RootModule().Resources[name].Primary.ID
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.defaultRun != id {
				return fmt.Errorf("default run gateway = %s, want %s (%s)", f.defaultRun, id, name)
			}
			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// The trailing slash in url must not plan a replacement.
				Config: providerBlock(f) + fmt.Sprintf(gatewaysConfig, "Prod tunnel", "default = true", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("willow_gateway.tunnel", "auth_secret"),
					resource.TestCheckResourceAttrWith("willow_gateway.tunnel", "url", func(v string) error {
						if !strings.Contains(v, "/mcp/tunnel/gw_tun_") {
							return fmt.Errorf("tunnel url = %s", v)
						}
						return nil
					}),
					resource.TestCheckResourceAttr("willow_gateway.edge", "url", "https://run.acme.com/"),
					resource.TestCheckResourceAttr("willow_gateway.edge", "isolated", "true"),
					defaultIs("willow_gateway.tunnel"),
				),
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(gatewaysConfig, "Prod", "", "default = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_gateway.tunnel", "label", "Prod"),
					defaultIs("willow_gateway.edge"),
				),
			},
			{
				// Someone removes the gateway in the dashboard.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.gateways = f.gateways[:len(f.gateways)-1]
				},
				Config:             providerBlock(f) + fmt.Sprintf(gatewaysConfig, "Prod", "", "default = true"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(gatewaysConfig, "Prod", "", "default = true"),
				Check:  defaultIs("willow_gateway.edge"),
			},
			{
				ResourceName:            "willow_gateway.tunnel",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"auth_secret"},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, g := range f.gateways {
				if g["type"] == "external" {
					return fmt.Errorf("gateway %v left after destroy", g["id"])
				}
			}
			return nil
		},
	})
}

func TestAccGatewayNeedsURLOrTunnel(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      providerBlock(f) + `resource "willow_gateway" "x" {}`,
				ExpectError: regexpMust(`Missing gateway URL`),
			},
			{
				Config: providerBlock(f) + `
resource "willow_gateway" "x" {
  tunnel = true
  url    = "https://x.io"
}`,
				ExpectError: regexpMust(`Conflicting gateway settings`),
			},
		},
	})
}

const agentConfig = `
resource "willow_background_agent" "triage" {
  slug   = "triage"
  name   = %[1]q
  status = "disabled"
  %[2]s

  platform_config = jsonencode({ model = "claude-sonnet" })
  capabilities = jsonencode({
    tools = [{ integration_slug = "github", enabled = true }]
  })
  settings = jsonencode({
    budget = { period = "month", limit_usd = 50 }
  })
  %[3]s
}
`

const agentTriggers = `triggers = jsonencode([{
    id       = "daily"
    type     = "scheduled"
    name     = "Daily triage"
    message  = "Triage new issues"
    schedule = { frequency = "daily", hour = 9, timezone = "Europe/London" }
  }])`

func TestAccBackgroundAgent(t *testing.T) {
	f := newFakeWillow(t)
	stored := func(check func(map[string]any) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, a := range f.agents {
				return check(a)
			}
			return fmt.Errorf("no agent stored")
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Re-planning proves hydrated triggers and merged settings settle.
				Config: providerBlock(f) + fmt.Sprintf(agentConfig, "Triage", `description = "Triages issues"`, agentTriggers),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("willow_background_agent.triage", "secret"),
					resource.TestCheckResourceAttr("willow_background_agent.triage", "status", "disabled"),
					resource.TestCheckResourceAttr("willow_background_agent.triage", "platform", "custom"),
					stored(func(a map[string]any) error {
						if a["status"] != "disabled" {
							return fmt.Errorf("stored status = %v", a["status"])
						}
						if a["managed_by"] != "terraform" {
							return fmt.Errorf("stored managed_by = %v", a["managed_by"])
						}
						if n := len(a["triggers"].([]any)); n != 1 {
							return fmt.Errorf("stored %d triggers", n)
						}
						return nil
					}),
				),
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(agentConfig, "Triage v2", `description = ""`, `triggers = jsonencode([])`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_background_agent.triage", "name", "Triage v2"),
					resource.TestCheckResourceAttr("willow_background_agent.triage", "description", ""),
					stored(func(a map[string]any) error {
						if n := len(a["triggers"].([]any)); n != 0 {
							return fmt.Errorf("removed triggers still stored: %d", n)
						}
						if a["description"] != "" {
							return fmt.Errorf("removed description still stored: %v", a["description"])
						}
						return nil
					}),
				),
			},
			{
				// A trigger added in the dashboard shows as drift.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, a := range f.agents {
						a["capabilities"].(map[string]any)["tools"] = []any{}
					}
				},
				Config:             providerBlock(f) + fmt.Sprintf(agentConfig, "Triage v2", "", ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(agentConfig, "Triage v2", "", ""),
			},
			{
				ResourceName:      "willow_background_agent.triage",
				ImportState:       true,
				ImportStateId:     "triage",
				ImportStateVerify: true,
				// Import reads the full JSON, including keys Willow adds that the config doesn't set.
				ImportStateVerifyIgnore: []string{"secret", "platform_config", "capabilities", "settings"},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.agents) != 0 {
				return fmt.Errorf("%d agents left after destroy", len(f.agents))
			}
			return nil
		},
	})
}
