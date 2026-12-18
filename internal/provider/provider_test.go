package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

var protoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"willow": providerserver.NewProtocol6WithError(New("test")()),
}

func providerBlock(f *fakeWillow) string {
	return fmt.Sprintf(`
provider "willow" {
  host      = %q
  api_token = %q
}
`, f.srv.URL, fakeToken)
}

const fullConfig = `
resource "willow_mcp_server" "github" {
  slug   = "github"
  name   = "GitHub %[1]s"
  status = "active"
  config = jsonencode({ url = "https://api.githubcopilot.com/mcp/?api_key=k3y" })
  headers = {
    Authorization = "Bearer secret-1-long-enough"
  }
  settings = {
    apiKey = "short"
  }
  timeout_ms = 120000
  auth = {
    type      = "proxy-oauth"
    client_id = "abc"
    auth_url  = "https://github.com/login/oauth/authorize"
    token_url = "https://github.com/login/oauth/access_token"
    client    = jsonencode({ client_secret = "s3cret" })
  }
}

resource "willow_toolkit" "triage" {
  slug  = "triage"
  name   = "%[1]s"
  status = "active"
  tools  = jsonencode({ (willow_mcp_server.github.id) = ["create_issue", "list_issues"] })
}

resource "willow_group" "eng" {
  name              = "Engineering"
  mcp_server_ids    = [willow_mcp_server.github.id]
  toolkit_ids       = [willow_toolkit.triage.id]
  show_draft_mcps   = false
}

resource "willow_guard" "secrets" {
  slug   = "no-secrets"
  name   = "No secrets"
  action = "redact"
  checks = jsonencode([{
    id        = "aws-key"
    type      = "regex"
    certainty = 10
    config    = { pattern = "AKIA[0-9A-Z]{16}" }
  }])
}
`

func TestAccFullLifecycle(t *testing.T) {
	f := newFakeWillow(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Apply, then the framework re-plans and fails on any diff:
				// this proves redacted secrets, hydrated guard checks and the
				// draft-then-publish toolkit all settle without drift.
				Config: providerBlock(f) + fmt.Sprintf(fullConfig, "Triage"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.github", "status", "active"),
					resource.TestCheckResourceAttrSet("willow_mcp_server.github", "id"),
					resource.TestCheckResourceAttr("willow_toolkit.triage", "status", "active"),
					resource.TestCheckResourceAttr("willow_group.eng", "mcp_server_ids.#", "1"),
					resource.TestCheckResourceAttr("willow_guard.secrets", "threshold", "5"),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						s := f.servers["github"]
						if s["managed_by"] != "terraform" {
							return fmt.Errorf("server managed_by = %v", s["managed_by"])
						}
						hs := s["request_settings"].(map[string]any)["headers"].([]any)
						if v := hs[0].(map[string]any)["value"]; v != "Bearer secret-1-long-enough" {
							return fmt.Errorf("stored header = %v", v)
						}
						for _, g := range f.groups {
							if g["managed_by"] != "terraform" {
								return fmt.Errorf("group managed_by = %v", g["managed_by"])
							}
						}
						return nil
					},
				),
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(fullConfig, "Triage v2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_toolkit.triage", "name", "Triage v2"),
					// The server is published, so the edit only lands if the
					// provider publishes its draft.
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if n := f.servers["github"]["name"]; n != "GitHub Triage v2" {
							return fmt.Errorf("live server name = %v", n)
						}
						return nil
					},
				),
			},
			{
				// Someone adds a server to the group in the dashboard: the
				// next plan must want to take it out again.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, g := range f.groups {
						g["integration_ids"] = append(g["integration_ids"].([]any), newID())
					}
				},
				Config:             providerBlock(f) + fmt.Sprintf(fullConfig, "Triage v2"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(fullConfig, "Triage v2"),
			},
			{
				ResourceName:            "willow_mcp_server.github",
				ImportState:             true,
				ImportStateId:           "github",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"headers", "settings", "config", "auth.client"},
			},
			{
				ResourceName:      "willow_group.eng",
				ImportState:       true,
				ImportStateId:     "Engineering",
				ImportStateVerify: true,
			},
			{
				ResourceName:      "willow_toolkit.triage",
				ImportState:       true,
				ImportStateId:     "triage",
				ImportStateVerify: true,
			},
			{
				ResourceName:      "willow_guard.secrets",
				ImportState:       true,
				ImportStateId:     "no-secrets",
				ImportStateVerify: true,
				// Imported checks carry the fields the server fills in.
				ImportStateVerifyIgnore: []string{"checks"},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if n := len(f.servers) + len(f.groups) + len(f.toolkits) + len(f.guards); n != 0 {
				return fmt.Errorf("%d objects left after destroy", n)
			}
			return nil
		},
	})
}

func TestAccMcpServerSlugTaken(t *testing.T) {
	f := newFakeWillow(t)
	f.servers["taken"] = map[string]any{"id": newID(), "slug": "taken", "name": "x", "status": "draft"}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(f) + `
resource "willow_mcp_server" "x" {
  slug   = "taken"
  name   = "X"
  config = jsonencode({ url = "https://example.com/mcp" })
}`,
			ExpectError: regexpMust(`slug taken`),
		}},
	})
}

func TestAccDataSources(t *testing.T) {
	f := newFakeWillow(t)
	f.servers["slack"] = map[string]any{"id": "11111111-1111-1111-1111-111111111111", "slug": "slack", "name": "Slack", "status": "active"}
	f.groups["22222222-2222-2222-2222-222222222222"] = map[string]any{
		"id": "22222222-2222-2222-2222-222222222222", "name": "Okta: Sales",
		"integration_ids": []any{"11111111-1111-1111-1111-111111111111"}, "toolkit_ids": []any{},
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(f) + `
data "willow_mcp_server" "slack" { slug = "slack" }
data "willow_group" "sales" { name = "Okta: Sales" }
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.willow_mcp_server.slack", "id", "11111111-1111-1111-1111-111111111111"),
				resource.TestCheckResourceAttr("data.willow_group.sales", "mcp_server_ids.#", "1"),
			),
		}},
	})
}
