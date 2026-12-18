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

// A group whose mcp_server_ids the config sets gains a server during the
// write (auto_assign_mcps, a dashboard edit): the create or update succeeds,
// keeps the group, and the next apply removes the server.
func TestAccGroupSetListGainsServerDuringWrite(t *testing.T) {
	f := newFakeWillow(t)
	config := func(ids string) string {
		return providerBlock(f) + `
resource "willow_mcp_server" "s" {
  slug   = "s"
  name   = "S"
  config = jsonencode({ url = "https://s.example.com/mcp" })
}
resource "willow_group" "g" {
  name           = "G"
  mcp_server_ids = ` + ids + `
}
`
	}
	gaining := func(on bool) func() {
		return func() { f.mu.Lock(); f.groupGainsServerOnWrite = on; f.mu.Unlock() }
	}
	var groupID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: gaining(true),
				Config:    config(`[willow_mcp_server.s.id]`),
				Check: func(s *terraform.State) error {
					groupID = s.RootModule().Resources["willow_group.g"].Primary.ID
					return nil
				},
				ExpectNonEmptyPlan: true,
			},
			{Config: config(`[]`), ExpectNonEmptyPlan: true},
			{
				PreConfig: gaining(false),
				Config:    config(`[]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("willow_group.g", plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr("willow_group.g", "id", &groupID),
					resource.TestCheckResourceAttr("willow_group.g", "mcp_server_ids.#", "0"),
				),
			},
			{Config: config(`[]`), PlanOnly: true},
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
