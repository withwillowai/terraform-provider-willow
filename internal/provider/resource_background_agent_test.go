package provider

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func agentServer(f *fakeWillow, body string) string {
	return providerBlock(f) + fmt.Sprintf(`
resource "willow_background_agent" "triage" {
  slug = "triage"
  name = "Triage"
  %s
}
`, body)
}

func storedAgent(f *fakeWillow, check func(a map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, a := range f.agents {
			return check(a)
		}
		return fmt.Errorf("no agent stored")
	}
}

func TestAccBackgroundAgentKeepsWhatConfigLeavesOut(t *testing.T) {
	f := newFakeWillow(t)
	owner := newID()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: agentServer(f, fmt.Sprintf(`
  short_description = "Triages"
  owner_ids         = [%q]
  %s
`, owner, agentTriggers)),
				Check: resource.TestCheckResourceAttr("willow_background_agent.triage", "status", "active"),
			},
			{
				// Disabled in the dashboard; nothing in the config changes.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, a := range f.agents {
						a["status"] = "disabled"
					}
				},
				Config: agentServer(f, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: storedAgent(f, func(a map[string]any) error {
					owners, _ := a["owner_ids"].([]any)
					triggers, _ := a["triggers"].([]any)
					if a["status"] != "disabled" || len(owners) != 1 || len(triggers) != 1 || a["short_description"] != "Triages" {
						return fmt.Errorf("stored agent = %v", a)
					}
					return nil
				}),
			},
			{
				Config: agentServer(f, `short_description = ""`),
				Check: storedAgent(f, func(a map[string]any) error {
					if a["short_description"] != "" {
						return fmt.Errorf("short_description = %v", a["short_description"])
					}
					return nil
				}),
			},
			{Config: agentServer(f, `short_description = ""`), PlanOnly: true},
		},
	})
}

const webhookTrigger = `triggers = jsonencode([{
    id      = "issues"
    type    = "webhook"
    name    = "Issue opened"
    webhook = { source = "custom", event = "issue.opened" }
  }])
  settings = jsonencode({
    output_destinations = [{ id = "ops", name = "Ops", type = "webhook", url = "https://ops.example.com/hook" }]
  })`

func TestAccBackgroundAgentWriteOnlySecrets(t *testing.T) {
	f := newFakeWillow(t)
	secrets := func(version int, trigger string) string {
		return fmt.Sprintf(`%s
  webhook_secrets_wo = {
    "trigger:issues"         = %q
    "output_destination:ops" = "dest-secret"
  }
  webhook_secrets_wo_version = %d
`, webhookTrigger, trigger, version)
	}
	sentSecret := func(want string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, w := range f.agentSecretWrites {
				if b, _ := json.Marshal(w); strings.Contains(string(b), want) {
					return nil
				}
			}
			return fmt.Errorf("no write sent %q", want)
		}
	}
	notInState := func(s *terraform.State) error {
		for k, v := range s.RootModule().Resources["willow_background_agent.triage"].Primary.Attributes {
			if strings.Contains(v, "hook-secret") || strings.Contains(v, "dest-secret") {
				return fmt.Errorf("secret stored in state attribute %s", k)
			}
		}
		return nil
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: agentServer(f, secrets(1, "hook-secret-1")),
				Check:  resource.ComposeAggregateTestCheckFunc(sentSecret("hook-secret-1"), sentSecret("dest-secret"), notInState),
			},
			{
				// A changed secret without a new version isn't sent: Terraform can't see it.
				Config: agentServer(f, secrets(1, "hook-secret-2")),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: agentServer(f, secrets(2, "hook-secret-2")),
				Check: resource.ComposeAggregateTestCheckFunc(
					sentSecret("hook-secret-2"), notInState,
					storedAgent(f, func(a map[string]any) error {
						wh := a["triggers"].([]any)[0].(map[string]any)["webhook"].(map[string]any)
						if wh["secret"] != "hook-secret-2" {
							return fmt.Errorf("stored webhook = %v", wh)
						}
						return nil
					}),
				),
			},
		},
	})
}

// A trigger or output destination the apply adds has no stored secret to
// keep, so its secret is sent without a new version.
func TestAccBackgroundAgentSendsSecretsOfNewWebhooks(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: agentServer(f, `description = "no webhooks yet"`)},
			{
				Config: agentServer(f, webhookTrigger+`
  webhook_secrets_wo = {
    "trigger:issues"         = "hook-new"
    "output_destination:ops" = "dest-new"
  }
`),
				Check: storedAgent(f, func(a map[string]any) error {
					wh := a["triggers"].([]any)[0].(map[string]any)["webhook"].(map[string]any)
					dest := a["settings"].(map[string]any)["output_destinations"].([]any)[0].(map[string]any)
					if wh["secret"] != "hook-new" || dest["secret"] != "dest-new" {
						return fmt.Errorf("stored webhook = %v, destination = %v", wh, dest)
					}
					return nil
				}),
			},
		},
	})
}

// A scheduled run between plan and apply changes the triggers the apply
// doesn't send; the apply still succeeds and the next plan is empty.
func TestAccBackgroundAgentScheduledRunDuringApply(t *testing.T) {
	f := newFakeWillow(t)
	f.agentRunsOnWrite = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: agentServer(f, `description = "v1"`)},
			{
				// Triggers added in the dashboard, which has already run them.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, a := range f.agents {
						a["triggers"] = []any{map[string]any{
							"id": "daily", "type": "scheduled", "enabled": true,
							"last_run_at": "2026-12-01T09:00:00Z",
						}}
					}
				},
				Config: agentServer(f, `description = "v2"`),
			},
			{Config: agentServer(f, `description = "v2"`), PlanOnly: true},
		},
	})
}

// A Willow from before ?live=true saves the edit as a draft; the apply says so
// instead of reporting a change that didn't happen.
func TestAccBackgroundAgentOldWillowDraftsEdit(t *testing.T) {
	f := newFakeWillow(t)
	f.agentDrafts = true
	f.agentIgnoresLive = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: agentServer(f, `description = "v1"`)},
			{
				Config:      agentServer(f, `description = "v2"`),
				ExpectError: regexpMust(`saved the edit as an unpublished draft`),
			},
		},
	})
}

func TestAccBackgroundAgentRefusesPlaintextSecrets(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      agentServer(f, `triggers = jsonencode([{ id = "x", type = "webhook", webhook = { source = "custom", secret = "plain" } }])`),
				PlanOnly:    true,
				ExpectError: regexpMust(`(?s)webhook_secrets_wo\["trigger:x"\]`),
			},
			{
				Config:      agentServer(f, `settings = jsonencode({ output_destinations = [{ id = "ops", secret = "plain" }] })`),
				PlanOnly:    true,
				ExpectError: regexpMust(`(?s)webhook_secrets_wo\["output_destination:ops"\]`),
			},
		},
	})
}

// With the Agent Drafts beta on, an edit lands in a draft unless it is
// written live; Terraform has no Publish step, so it writes live.
func TestAccBackgroundAgentEditsGoLive(t *testing.T) {
	f := newFakeWillow(t)
	f.agentDrafts = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: agentServer(f, `description = "v1"`)},
			{
				Config: agentServer(f, `description = "v2"`),
				Check: storedAgent(f, func(a map[string]any) error {
					if a["description"] != "v2" || a["draft"] != nil {
						return fmt.Errorf("live description = %v, draft = %v", a["description"], a["draft"])
					}
					return nil
				}),
			},
			{
				// A dashboard draft stays the dashboard's: the plan compares live values.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					for _, a := range f.agents {
						a["draft"] = map[string]any{"description": "dashboard draft"}
					}
				},
				Config:   agentServer(f, `description = "v2"`),
				PlanOnly: true,
			},
		},
	})
}

// The create endpoint takes no status: an agent meant to start disabled gets
// its triggers only with the status.
func TestAccBackgroundAgentCreateDisabled(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: agentServer(f, `status = "disabled"
  `+agentTriggers),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_background_agent.triage", "status", "disabled"),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if _, sent := f.agentCreates[0]["triggers"]; sent {
							return fmt.Errorf("create sent triggers while the agent is active")
						}
						return nil
					},
					storedAgent(f, func(a map[string]any) error {
						if n := len(a["triggers"].([]any)); n != 1 || a["status"] != "disabled" {
							return fmt.Errorf("stored %d triggers, status %v", n, a["status"])
						}
						return nil
					}),
				),
			},
		},
	})
}

// In an org that needs approval a new agent waits for an approver; the apply
// says so and leaves it there instead of failing and deleting it.
func TestAccBackgroundAgentAwaitsApproval(t *testing.T) {
	f := newFakeWillow(t)
	f.agentsNeedApproval = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: agentServer(f, `status = "active"`),
				Check: storedAgent(f, func(a map[string]any) error {
					if a["status"] != "pending_approval" {
						return fmt.Errorf("stored status = %v", a["status"])
					}
					return nil
				}),
			},
			{Config: agentServer(f, `status = "active"`), PlanOnly: true},
			{
				Config: agentServer(f, `status = "active"
  description = "v2"`),
				Check: storedAgent(f, func(a map[string]any) error {
					if a["description"] != "v2" || a["status"] != "pending_approval" {
						return fmt.Errorf("stored agent = %v", a)
					}
					return nil
				}),
			},
		},
	})
}
