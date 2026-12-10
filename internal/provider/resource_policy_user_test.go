package provider

import (
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	blockMcpPolicy  = "55555555-5555-5555-5555-555555555555"
	blockSkillsAll  = "66666666-6666-6666-6666-666666666666"
	warnMcpPolicy   = "77777777-7777-7777-7777-777777777777"
	securityGroupID = "88888888-8888-8888-8888-888888888888"
	adaID           = "99999999-9999-9999-9999-999999999999"
	bobID           = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
)

// seedPolicies is an org whose Shadow AI rules moved to policies: unmanaged
// MCP servers are blocked for the security group and Bob.
func seedPolicies(f *fakeWillow) {
	f.userIDs["ada@acme.com"] = adaID
	f.userIDs["bob@acme.com"] = bobID
	f.policies[blockMcpPolicy] = map[string]any{
		"id": blockMcpPolicy, "type": "capability.mcp_server",
		"audience": map[string]any{
			"name":    "Security",
			"include": map[string]any{"groups": []any{securityGroupID}, "users": []any{bobID}},
		},
		"targets": []any{map[string]any{"kind": "unmanaged"}},
		"value":   map[string]any{"action": "block"},
		"enabled": true,
	}
	f.policies[warnMcpPolicy] = map[string]any{
		"id": warnMcpPolicy, "type": "capability.mcp_server",
		"audience": map[string]any{
			"name":    "Security",
			"include": map[string]any{"groups": []any{securityGroupID}},
		},
		"targets": []any{map[string]any{"kind": "capability_hash", "id": "abc"}},
		"value":   map[string]any{"action": "warn"},
		"enabled": true,
	}
	f.policies[blockSkillsAll] = map[string]any{
		"id": blockSkillsAll, "type": "capability.skill",
		"audience": map[string]any{"name": "Everyone", "include": map[string]any{"all": true}},
		"targets":  []any{map[string]any{"kind": "unmanaged"}},
		"value":    map[string]any{"action": "block"},
		"enabled":  true,
	}
}

func policyUsers(f *fakeWillow, id string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	users, _ := f.policies[id]["audience"].(map[string]any)["include"].(map[string]any)["users"].([]any)
	return slices.Clone(users)
}

func expectPolicyUser(f *fakeWillow, id, userID string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := slices.Contains(policyUsers(f, id), any(userID)); got != want {
			return fmt.Errorf("policy %s has user %s = %v, want %v", id, userID, got, want)
		}
		return nil
	}
}

const policyUserConfig = `
data "willow_policy" "block_unmanaged_mcp" {
  type          = "capability.mcp_server"
  audience_name = "Security"
  target_kind   = "unmanaged"
}

resource "willow_policy_user" "ada" {
  policy_id = data.willow_policy.block_unmanaged_mcp.id
  email     = "ada@acme.com"
}
`

func TestAccPolicyUser(t *testing.T) {
	f := newFakeWillow(t)
	seedPolicies(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + policyUserConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.willow_policy.block_unmanaged_mcp", "id", blockMcpPolicy),
					resource.TestCheckResourceAttr("data.willow_policy.block_unmanaged_mcp", "group_ids.#", "1"),
					resource.TestCheckResourceAttr("willow_policy_user.ada", "id", blockMcpPolicy+"/ada@acme.com"),
					expectPolicyUser(f, blockMcpPolicy, adaID, true),
					// Non-authoritative: the dashboard's user stays.
					expectPolicyUser(f, blockMcpPolicy, bobID, true),
					expectPolicyUser(f, warnMcpPolicy, adaID, false),
				),
			},
			{
				// Someone removes Ada on the Policies page: the next plan
				// adds her back.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.policies[blockMcpPolicy]["audience"].(map[string]any)["include"].(map[string]any)["users"] = []any{bobID}
				},
				Config:             providerBlock(f) + policyUserConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: providerBlock(f) + policyUserConfig,
				Check:  expectPolicyUser(f, blockMcpPolicy, adaID, true),
			},
			{
				ResourceName:      "willow_policy_user.ada",
				ImportState:       true,
				ImportStateId:     blockMcpPolicy + "/ada@acme.com",
				ImportStateVerify: true,
			},
			{
				ResourceName:  "willow_policy_user.ada",
				ImportState:   true,
				ImportStateId: "ada@acme.com",
				ExpectError:   regexpMust(`Expected <policy_id>/<email>`),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			users := policyUsers(f, blockMcpPolicy)
			if slices.Contains(users, any(adaID)) {
				return fmt.Errorf("destroy left Ada in the policy")
			}
			if !slices.Contains(users, any(bobID)) {
				return fmt.Errorf("destroy removed Bob, whom the dashboard added")
			}
			return nil
		},
	})
}

func TestAccPolicyLookupNeedsOneMatch(t *testing.T) {
	f := newFakeWillow(t)
	seedPolicies(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(f) + `
data "willow_policy" "security" {
  type          = "capability.mcp_server"
  audience_name = "Security"
}
`,
			ExpectError: regexpMust(`Expected exactly one matching policy, found 2`),
		}},
	})
}

func TestAccPolicyUserOnPolicyForEveryone(t *testing.T) {
	f := newFakeWillow(t)
	seedPolicies(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(f) + `
resource "willow_policy_user" "ada" {
  policy_id = "` + blockSkillsAll + `"
  email     = "ada@acme.com"
}
`,
			ExpectError: regexpMust(`everyone in the organization`),
		}},
	})
}
