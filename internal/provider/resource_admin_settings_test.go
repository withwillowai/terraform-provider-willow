package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const adminsConfig = `
resource "willow_admin_role" "auditors" {
  name   = "Auditors"
  scopes = %[1]s
}

resource "willow_admin_user" "ann" {
  name        = "Ann"
  email       = "ann@acme.com"
  %[2]s
  send_invite = false
}

resource "willow_admin_user" "ops" {
  name  = "Ops"
  email = "Ops@acme.com"
  role  = %[3]q
}

resource "willow_sso" "this" {
  type              = "okta"
  oauth_config      = jsonencode({ clientId = "cid", clientSecret = "okta-secret-0123456789", issuer = "https://acme.okta.com" })
  enforce_sso       = true
  break_glass_email = willow_admin_user.ops.email
}
`

func TestAccAdminsRolesAndSSO(t *testing.T) {
	f := newFakeWillow(t)
	cfg := func(scopes, annRole, opsRole string) string {
		return providerBlock(f) + fmt.Sprintf(adminsConfig, scopes, annRole, opsRole)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.admins) != 1 || len(f.roles) != 0 {
				return fmt.Errorf("left %d admins and %d roles", len(f.admins), len(f.roles))
			}
			if f.settings["/api/admin/settings/auth"]["enforce_sso"] != false {
				return fmt.Errorf("SSO still enforced after destroy")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg(`["audit:read"]`, "role_id = willow_admin_role.auditors.id", "owner"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("willow_admin_user.ann", "role_id", "willow_admin_role.auditors", "id"),
					resource.TestCheckNoResourceAttr("willow_admin_user.ann", "role"),
					resource.TestCheckResourceAttr("willow_sso.this", "id", "sso"),
					resource.TestCheckResourceAttr("willow_sso.this", "break_glass_email", "Ops@acme.com"),
				),
			},
			{
				Config: cfg(`["audit:read", "monitor:read"]`, `role = "it"`, "owner"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_admin_role.auditors", "scopes.#", "2"),
					resource.TestCheckResourceAttr("willow_admin_user.ann", "role", "it"),
					resource.TestCheckNoResourceAttr("willow_admin_user.ann", "role_id"),
				),
			},
			{
				// The break-glass owner can't be demoted while SSO names it.
				Config:      cfg(`["audit:read", "monitor:read"]`, `role = "it"`, "it"),
				ExpectError: regexp.MustCompile(`break-glass`),
			},
			{
				ResourceName:            "willow_admin_user.ann",
				ImportState:             true,
				ImportStateId:           "ann@acme.com",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"send_invite"},
			},
			{
				ResourceName:      "willow_admin_role.auditors",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// The client secret comes back as a hint, so the import can't
				// recover it; plan after import must still be clean.
				ResourceName:            "willow_sso.this",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"oauth_config"},
			},
			{
				// Someone rotates the client secret in the dashboard.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.settings["/api/admin/settings/auth"]["oauth_config"].(map[string]any)["clientSecret"] = "rotated-secret-abcdefgh"
				},
				Config:             cfg(`["audit:read", "monitor:read"]`, `role = "it"`, "owner"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: cfg(`["audit:read", "monitor:read"]`, `role = "it"`, "owner"),
			},
		},
	})
}

const settingsConfig = `
resource "willow_ai_provider" "this" {
  type       = "openai"
  api_key    = "sk-test-0123456789abcdef"
  fast_model = %[1]q
}

resource "willow_log_providers" "this" {
  transports = jsonencode([
    { type = "splunk", host = "splunk.acme.com", token = "splunk-token-0123456789" },
  ])
}

resource "willow_otlp_export" "this" {
  enabled  = true
  endpoint = "https://ingress.eu2.coralogix.com:443"
  api_key  = "cx-key-0123456789abcdef"
  headers  = { "CX-Application-Name" = "willow" }
  %[2]s
}
`

func TestAccOrgSettings(t *testing.T) {
	f := newFakeWillow(t)
	cfg := func(model, extra string) string {
		return providerBlock(f) + fmt.Sprintf(settingsConfig, model, extra)
	}
	stored := func(path, key string) any {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.settings[path][key]
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if stored("/api/admin/settings/ai", "api_key") != nil {
				return fmt.Errorf("AI key left after destroy")
			}
			if got := stored("/api/admin/settings/log-providers", "transports"); len(got.([]any)) != 0 {
				return fmt.Errorf("log providers left after destroy: %v", got)
			}
			if stored("/api/admin/settings/otlp-export", "enabled") != false {
				return fmt.Errorf("OTLP export still on after destroy")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg("gpt-4.1-mini", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_ai_provider.this", "api_key_set", "true"),
					resource.TestCheckResourceAttr("willow_otlp_export.this", "forward_logs", "true"),
					func(*terraform.State) error {
						if stored("/api/admin/settings/ai", "api_key") != "sk-test-0123456789abcdef" {
							return fmt.Errorf("AI key not sent")
						}
						return nil
					},
				),
			},
			{
				Config: cfg("gpt-4.1", "forward_logs = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_ai_provider.this", "fast_model", "gpt-4.1"),
					resource.TestCheckResourceAttr("willow_otlp_export.this", "forward_logs", "false"),
				),
			},
			{
				// The splunk token is changed outside Terraform.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.settings["/api/admin/settings/log-providers"]["transports"].([]any)[0].(map[string]any)["token"] = "another-token-zzzzzzzzzz"
				},
				Config:             cfg("gpt-4.1", "forward_logs = false"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				// The AI key is removed in the dashboard.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.settings["/api/admin/settings/ai"]["api_key"] = nil
				},
				Config:             cfg("gpt-4.1", "forward_logs = false"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: cfg("gpt-4.1", "forward_logs = false"),
			},
			{
				ResourceName:            "willow_otlp_export.this",
				ImportState:             true,
				ImportStateId:           "anything",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"api_key"},
			},
		},
	})
}
