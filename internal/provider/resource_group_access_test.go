package provider

import (
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	slackID   = "11111111-1111-1111-1111-111111111111"
	githubID  = "33333333-3333-3333-3333-333333333333"
	toolkitID = "44444444-4444-4444-4444-444444444444"
	scimGroup = "22222222-2222-2222-2222-222222222222"
)

// seedScimGroup is an Okta group that already has Slack from the dashboard.
func seedScimGroup(f *fakeWillow) {
	f.servers["slack"] = map[string]any{"id": slackID, "slug": "slack", "name": "Slack", "status": "active"}
	f.servers["github"] = map[string]any{"id": githubID, "slug": "github", "name": "GitHub", "status": "active"}
	f.toolkits[toolkitID] = map[string]any{"id": toolkitID, "slug": "triage", "name": "Triage", "status": "active"}
	f.groups[scimGroup] = map[string]any{
		"id": scimGroup, "name": "Okta: Sales",
		"integration_ids": []any{slackID}, "toolkit_ids": []any{},
		"settings": map[string]any{"scimExternalId": "okta-1"},
	}
}

func groupHas(f *fakeWillow, key, id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids, _ := f.groups[scimGroup][key].([]any)
	return slices.Contains(ids, any(id))
}

func expectGroup(f *fakeWillow, key, id string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := groupHas(f, key, id); got != want {
			return fmt.Errorf("group %s contains %s = %v, want %v", key, id, got, want)
		}
		return nil
	}
}

const scimAccessConfig = `
data "willow_group" "sales" {
  name = "Okta: Sales"
}

data "willow_mcp_server" "github" {
  slug = "github"
}

resource "willow_group_mcp_server" "sales_github" {
  group_id      = data.willow_group.sales.id
  mcp_server_id = data.willow_mcp_server.github.id
}

resource "willow_group_toolkit" "sales_triage" {
  group_id   = data.willow_group.sales.id
  toolkit_id = "` + toolkitID + `"
}
`

func TestAccGroupAccessOnScimGroup(t *testing.T) {
	f := newFakeWillow(t)
	seedScimGroup(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + scimAccessConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_group_mcp_server.sales_github", "id", scimGroup+"/"+githubID),
					expectGroup(f, "integration_ids", githubID, true),
					// Non-authoritative: the dashboard's server stays.
					expectGroup(f, "integration_ids", slackID, true),
					expectGroup(f, "toolkit_ids", toolkitID, true),
				),
			},
			{
				// Someone removes GitHub in the dashboard: the next plan puts
				// it back.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.groups[scimGroup]["integration_ids"] = []any{slackID}
				},
				Config:             providerBlock(f) + scimAccessConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: providerBlock(f) + scimAccessConfig,
				Check:  expectGroup(f, "integration_ids", githubID, true),
			},
			{
				ResourceName:      "willow_group_mcp_server.sales_github",
				ImportState:       true,
				ImportStateId:     scimGroup + "/" + githubID,
				ImportStateVerify: true,
			},
			{
				ResourceName:  "willow_group_toolkit.sales_triage",
				ImportState:   true,
				ImportStateId: "not-an-id",
				ExpectError:   regexpMust(`Expected <group_id>/<toolkit_id>`),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if _, ok := f.groups[scimGroup]; !ok {
				return fmt.Errorf("destroy deleted the SCIM group")
			}
			for _, c := range []struct {
				key, id string
				want    bool
			}{
				{"integration_ids", githubID, false},
				{"integration_ids", slackID, true},
				{"toolkit_ids", toolkitID, false},
			} {
				if err := expectGroup(f, c.key, c.id, c.want)(nil); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func TestAccGroupAccessFollowsScimRename(t *testing.T) {
	f := newFakeWillow(t)
	seedScimGroup(f)
	config := providerBlock(f) + fmt.Sprintf(`
resource "willow_group_mcp_server" "x" {
  group_id      = %q
  mcp_server_id = %q
}
`, scimGroup, githubID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.groups[scimGroup]["name"] = "Okta: Sales EMEA"
				},
				Config: config,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			return expectGroup(f, "integration_ids", githubID, false)(nil)
		},
	})
}

// The report that led to willow_group_mcp_server: declaring the Okta group as
// a willow_group tries to create it again.
func TestAccGroupResourceRefusesExistingGroup(t *testing.T) {
	f := newFakeWillow(t)
	seedScimGroup(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + `
resource "willow_group" "sales" {
  name = "Okta: Sales"
}`,
				ExpectError: regexpMust(`already exists`),
			},
		},
	})
}
