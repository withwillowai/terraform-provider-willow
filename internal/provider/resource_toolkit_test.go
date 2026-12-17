package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const toolkitConfig = `
resource "willow_mcp_server" "docs" {
  slug   = "docs"
  name   = "Docs"
  config = jsonencode({ url = "https://docs.example.com/mcp" })
}

resource "willow_toolkit" "triage" {
  slug  = "triage"
  name  = "Triage"
  tools = jsonencode({ (willow_mcp_server.docs.id) = "all" })
  %s
}
`

func toolkitServer(f *fakeWillow, extra string) string {
	return providerBlock(f) + fmt.Sprintf(toolkitConfig, extra)
}

func storedToolkit(f *fakeWillow, check func(t map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, t := range f.toolkits {
			if t["slug"] == "triage" {
				return check(t)
			}
		}
		return fmt.Errorf("no toolkit triage")
	}
}

func TestAccToolkitDraftAndKeptSettings(t *testing.T) {
	f := newFakeWillow(t)
	prompts := map[string]any{"items": []any{map[string]any{"name": "Triage", "slug": "triage", "outputContent": "Triage this"}}}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: toolkitServer(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_toolkit.triage", "status", "draft"),
					storedToolkit(f, func(t map[string]any) error {
						if t["status"] != "draft" {
							return fmt.Errorf("stored status = %v", t["status"])
						}
						return nil
					}),
				),
			},
			{
				// Published, described and given a prompt in the dashboard.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, t := range f.toolkits {
						t["status"], t["description"], t["prompts"] = "active", "From the dashboard", prompts
					}
				},
				Config:   toolkitServer(f, ""),
				PlanOnly: true,
			},
			{
				Config: toolkitServer(f, `resources = jsonencode([])`),
				Check: storedToolkit(f, func(t map[string]any) error {
					if t["status"] != "active" || t["description"] != "From the dashboard" || t["prompts"] == nil {
						return fmt.Errorf("stored toolkit = %v", t)
					}
					p := f.toolkitPatches[len(f.toolkitPatches)-1]
					if _, sent := p["prompts"]; sent || p["description"] != nil || p["status"] != nil {
						return fmt.Errorf("resources edit sent %v", p)
					}
					return nil
				}),
			},
			{Config: toolkitServer(f, `resources = jsonencode([])`), PlanOnly: true},
		},
	})
}

// Publishing is a second call after the create; if it fails, the toolkit is
// not left behind to be replaced on the next apply.
func TestAccToolkitPublishFails(t *testing.T) {
	f := newFakeWillow(t)
	f.denyToolkitPublish = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      toolkitServer(f, `status = "active"`),
				ExpectError: regexpMust(`(?s)toolkits:publish.*creates it again`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.denyToolkitPublish = false
					if len(f.toolkits) != 0 {
						t.Errorf("%d toolkits left after the failed publish", len(f.toolkits))
					}
				},
				Config: toolkitServer(f, `status = "active"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_toolkit.triage", plancheck.ResourceActionCreate),
					},
				},
				Check: resource.TestCheckResourceAttr("willow_toolkit.triage", "status", "active"),
			},
		},
	})
}
