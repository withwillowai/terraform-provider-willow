package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func groupConfig(f *fakeWillow, extra string) string {
	return providerBlock(f) + fmt.Sprintf(`
resource "willow_mcp_server" "docs" {
  slug   = "docs"
  name   = "Docs"
  config = jsonencode({ url = "https://docs.example.com/mcp" })
}

resource "willow_group" "eng" {
  name = "Engineering"
  %s
}
`, extra)
}

func storedGroup(f *fakeWillow, check func(g map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, g := range f.groups {
			if g["name"] == "Engineering" {
				return check(g)
			}
		}
		return fmt.Errorf("no group Engineering")
	}
}

func TestAccGroupKeepsWhatConfigLeavesOut(t *testing.T) {
	f := newFakeWillow(t)
	managed := `
  show_draft_mcps = true
  mcp_server_ids  = [willow_mcp_server.docs.id]
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: groupConfig(f, managed)},
			{
				Config: groupConfig(f, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: storedGroup(f, func(g map[string]any) error {
					s, _ := g["settings"].(map[string]any)
					ids, _ := g["integration_ids"].([]any)
					if s["show_draft_mcps"] != true || len(ids) != 1 {
						return fmt.Errorf("stored group = %v", g)
					}
					return nil
				}),
			},
			{
				Config: groupConfig(f, `
  show_draft_mcps = false
  mcp_server_ids  = []
`),
				Check: storedGroup(f, func(g map[string]any) error {
					s, _ := g["settings"].(map[string]any)
					ids, _ := g["integration_ids"].([]any)
					if s["show_draft_mcps"] != false || len(ids) != 0 {
						return fmt.Errorf("stored group = %v", g)
					}
					return nil
				}),
			},
			{
				ResourceName:      "willow_group.eng",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Imported with nothing configured: nothing to change.
				Config: groupConfig(f, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A group that gets every new MCP server can be renamed in the same apply
// that creates one.
func TestAccGroupRenameWhileGainingServer(t *testing.T) {
	f := newFakeWillow(t)
	config := func(name string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "willow_group" "eng" {
  name             = %q
  auto_assign_mcps = true
}
`, name)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("Eng")},
			{
				PreConfig: func() { f.mu.Lock(); f.groupGainsServerOnWrite = true; f.mu.Unlock() },
				Config:    config("Engineering"),
			},
			{
				PreConfig: func() { f.mu.Lock(); f.groupGainsServerOnWrite = false; f.mu.Unlock() },
				Config:    config("Engineering"),
				PlanOnly:  true,
			},
		},
	})
}
