package provider

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const minimalServerConfig = `
resource "willow_mcp_server" "docs" {
  slug   = "docs"
  name   = %q
  config = jsonencode({ url = "https://docs.example.com/mcp" })
  %s
}
`

func minimalServer(f *fakeWillow, name, extra string) string {
	return providerBlock(f) + fmt.Sprintf(minimalServerConfig, name, extra)
}

// dashboardServer is a published server as the dashboard leaves it: settings
// and sign-in the configuration below never mentions.
func dashboardServer(f *fakeWillow) {
	f.servers["docs"] = map[string]any{
		"id": newID(), "slug": "docs", "name": "Docs", "description": "Set in the dashboard",
		"logo_url": "https://cdn.example.com/docs.png", "status": "active", "connector_id": "proxy-mcp",
		"mcp_proxy": prettify(`{"url":"https://docs.example.com/mcp"}`),
		"auth_settings": map[string]any{
			"authType": "proxy-oauth", "clientId": "dash-client", "clientSecret": "dash-secret",
			"client": map[string]any{"client_id": "dcr", "client_secret": "dcr-secret"}, "localAuth": true,
		},
		"request_settings": map[string]any{
			"headers":       []any{map[string]any{"key": "X-Tenant", "value": "acme"}},
			"settings":      map[string]any{},
			"timeoutMs":     float64(300000),
			"newToolsMode":  "disabled",
			"proxySettings": map[string]any{"autoSyncTools": false, "disableTools": true, "localMcp": false},
		},
		"metadata":   map[string]any{"team": "docs"},
		"managed_by": nil, "gateway_id": nil, "oauth_on_gateway": false,
	}
}

func lastServerPatch(f *fakeWillow) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return lastServerPatchLocked(f)
}

// lastServerPatchLocked is lastServerPatch inside storedServer, which holds the lock.
func lastServerPatchLocked(f *fakeWillow) map[string]any {
	if len(f.serverPatches) == 0 {
		return nil
	}
	return f.serverPatches[len(f.serverPatches)-1]
}

func TestAccMcpServerCreatesDraft(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: minimalServer(f, "Docs", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "status", "draft"),
					storedServer(f, "docs", func(s map[string]any) error {
						if s["status"] != "draft" {
							return fmt.Errorf("stored status = %v", s["status"])
						}
						return nil
					}),
				),
			},
			{
				// Published in the dashboard: a configuration without status keeps it.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.servers["docs"]["status"] = "active"
				},
				Config:   minimalServer(f, "Docs", ""),
				PlanOnly: true,
			},
			{
				// One that says draft takes it back.
				Config:             minimalServer(f, "Docs", `status = "draft"`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// planWarnings records the summary of every warning the provider plans.
type planWarnings struct {
	tfprotov6.ProviderServer
	mu        sync.Mutex
	summaries []string
}

func (p *planWarnings) PlanResourceChange(ctx context.Context, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	resp, err := p.ProviderServer.PlanResourceChange(ctx, req)
	if resp != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, d := range resp.Diagnostics {
			if d.Severity == tfprotov6.DiagnosticSeverityWarning {
				p.summaries = append(p.summaries, d.Summary)
			}
		}
	}
	return resp, err
}

// take returns the warnings planned since the last take.
func (p *planWarnings) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.summaries
	p.summaries = nil
	return out
}

func warningFactories(w *planWarnings) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"willow": func() (tfprotov6.ProviderServer, error) {
			s, err := protoV6ProviderFactories["willow"]()
			w.ProviderServer = s
			return w, err
		},
	}
}

func expectDraftWarning(w *planWarnings, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := slices.Contains(w.take(), "The new MCP server is created as a draft")
		if got != want {
			return fmt.Errorf("draft warning planned = %v, want %v", got, want)
		}
		return nil
	}
}

// A plan warns that a new server left without status is created as a draft.
func TestAccMcpServerCreateDraftWarning(t *testing.T) {
	f := newFakeWillow(t)
	w := &planWarnings{}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warningFactories(w),
		Steps: []resource.TestStep{
			{Config: minimalServer(f, "Docs", ""), Check: expectDraftWarning(w, true)},
			{
				// A replacement under the same slug keeps its status.
				Config: minimalServer(f, "Docs", ""),
				Taint:  []string{"willow_mcp_server.docs"},
				Check:  expectDraftWarning(w, false),
			},
			{Config: minimalServer(f, "Docs", ""), Destroy: true, Check: func(*terraform.State) error { w.take(); return nil }},
			{Config: minimalServer(f, "Docs", `status = "active"`), Check: expectDraftWarning(w, false)},
		},
	})
}

// A published server replaced under its slug comes back published, though the
// configuration leaves status out.
func TestAccMcpServerReplacementKeepsStatus(t *testing.T) {
	f := newFakeWillow(t)
	addExternalGateways(f, "gw_prod")
	stored := func(status string, gatewayID any) resource.TestCheckFunc {
		return storedServer(f, "docs", func(s map[string]any) error {
			if s["status"] != status || s["gateway_id"] != gatewayID {
				return fmt.Errorf("stored status=%v gateway_id=%v, want %v %v", s["status"], s["gateway_id"], status, gatewayID)
			}
			return nil
		})
	}
	var firstID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: minimalServer(f, "Docs", `status = "active"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					stored("active", nil),
					func(s *terraform.State) error {
						firstID = s.RootModule().Resources["willow_mcp_server.docs"].Primary.ID
						return nil
					},
				),
			},
			{
				Config: minimalServer(f, "Docs", ""),
				Taint:  []string{"willow_mcp_server.docs"},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "status", "active"),
					stored("active", nil),
					func(s *terraform.State) error {
						if s.RootModule().Resources["willow_mcp_server.docs"].Primary.ID == firstID {
							return fmt.Errorf("server was not replaced")
						}
						return nil
					},
				),
			},
			{
				Config: minimalServer(f, "Docs", `gateway_id = "gw_prod"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "status", "active"),
					stored("active", "gw_prod"),
				),
			},
			{Config: minimalServer(f, "Docs", `gateway_id = "gw_prod"`), PlanOnly: true},
		},
	})
}

// A new slug can't find the server it replaces, so the replacement is a draft
// unless the configuration says active.
func TestAccMcpServerSlugChangeCreatesDraft(t *testing.T) {
	f := newFakeWillow(t)
	renamed := strings.Replace(minimalServerConfig, `slug   = "docs"`, `slug   = "docs-v2"`, 1)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: minimalServer(f, "Docs", `status = "active"`)},
			{
				Config: providerBlock(f) + fmt.Sprintf(renamed, "Docs", ""),
				Check: storedServer(f, "docs-v2", func(s map[string]any) error {
					if s["status"] != "draft" {
						return fmt.Errorf("stored status = %v", s["status"])
					}
					return nil
				}),
			},
		},
	})
}

// Willow trims names and descriptions; a heredoc ends in a newline.
func TestAccMcpServerTrimmedStrings(t *testing.T) {
	f := newFakeWillow(t)
	extra := "description = <<-EOT\n    Docs search.\n  EOT\n  logo_url = \" https://cdn.example.com/d.png \""
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: minimalServer(f, " Docs ", extra),
				Check: storedServer(f, "docs", func(s map[string]any) error {
					if s["name"] != "Docs" || s["description"] != "Docs search." {
						return fmt.Errorf("stored name=%q description=%q", s["name"], s["description"])
					}
					return nil
				}),
			},
			{Config: minimalServer(f, " Docs ", extra), PlanOnly: true},
		},
	})
}

func TestAccMcpServerImportTrimmedStrings(t *testing.T) {
	f := newFakeWillow(t)
	f.servers["docs"] = map[string]any{
		"id": newID(), "slug": "docs", "name": "Docs", "description": "Docs search.", "status": "draft",
		"connector_id": "proxy-mcp", "mcp_proxy": prettify(`{"url":"https://docs.example.com/mcp"}`),
		"request_settings": map[string]any{"headers": []any{}},
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: minimalServer(f, "Docs ", "description = <<-EOT\n    Docs search.\n  EOT") + `
import {
  to = willow_mcp_server.docs
  id = "docs"
}
`,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionNoop),
				},
			},
		}},
	})
}

// Willow returns every header value as ********.
func TestAccMcpServerMaskedHeaders(t *testing.T) {
	f := newFakeWillow(t)
	headers := `headers = { Authorization = "Bearer upstream-token", X-Plain = "visible" }`
	storedHeaders := func(want map[string]string) resource.TestCheckFunc {
		return storedServer(f, "docs", func(s map[string]any) error {
			got := map[string]string{}
			for _, h := range s["request_settings"].(map[string]any)["headers"].([]any) {
				hm := h.(map[string]any)
				got[hm["key"].(string)] = hm["value"].(string)
			}
			if !reflect.DeepEqual(got, want) {
				return fmt.Errorf("stored headers = %v, want %v", got, want)
			}
			return nil
		})
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: minimalServer(f, "Docs", headers),
				Check:  storedHeaders(map[string]string{"Authorization": "Bearer upstream-token", "X-Plain": "visible"}),
			},
			{Config: minimalServer(f, "Docs", headers), PlanOnly: true},
			{
				// Another edit leaves the request settings alone.
				Config: minimalServer(f, "Docs 2", headers),
				Check: resource.ComposeAggregateTestCheckFunc(
					storedHeaders(map[string]string{"Authorization": "Bearer upstream-token", "X-Plain": "visible"}),
					func(*terraform.State) error {
						if p := lastServerPatch(f); p["request_settings"] != nil || p["auth_settings"] != nil {
							return fmt.Errorf("name edit sent %v", p)
						}
						return nil
					},
				),
			},
			{
				// A header added in the dashboard shows as drift and is removed.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					rs := f.servers["docs"]["request_settings"].(map[string]any)
					rs["headers"] = append(rs["headers"].([]any), map[string]any{"key": "X-Extra", "value": "x"})
				},
				Config: minimalServer(f, "Docs 2", headers),
				Check:  storedHeaders(map[string]string{"Authorization": "Bearer upstream-token", "X-Plain": "visible"}),
			},
			{
				Config: minimalServer(f, "Docs 2", "headers = {}"),
				Check:  storedHeaders(map[string]string{}),
			},
			{Config: minimalServer(f, "Docs 2", "headers = {}"), PlanOnly: true},
		},
	})
}

// A configuration that leaves attributes out doesn't manage them: importing a
// dashboard server plans nothing, and editing one field keeps the rest.
func TestAccMcpServerKeepsWhatConfigLeavesOut(t *testing.T) {
	f := newFakeWillow(t)
	dashboardServer(f)
	importBlock := `
import {
  to = willow_mcp_server.docs
  id = "docs"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: minimalServer(f, "Docs", "") + importBlock,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionNoop),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "status", "active"),
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "auth.type", "proxy-oauth"),
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "disable_tools", "true"),
					resource.TestCheckResourceAttr("willow_mcp_server.docs", "auto_sync_tools", "false"),
				),
			},
			{
				Config: minimalServer(f, "Docs v2", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					storedServer(f, "docs", func(s map[string]any) error {
						auth := s["auth_settings"].(map[string]any)
						rs := s["request_settings"].(map[string]any)
						ps := rs["proxySettings"].(map[string]any)
						switch {
						case s["name"] != "Docs v2" || s["status"] != "active":
							return fmt.Errorf("name=%v status=%v", s["name"], s["status"])
						case s["description"] != "Set in the dashboard" || s["logo_url"] != "https://cdn.example.com/docs.png":
							return fmt.Errorf("description=%v logo_url=%v", s["description"], s["logo_url"])
						case auth["clientSecret"] != "dash-secret" || auth["localAuth"] != true || auth["client"] == nil:
							return fmt.Errorf("auth = %v", auth)
						case rs["newToolsMode"] != "disabled" || rs["timeoutMs"] != float64(300000) || len(rs["headers"].([]any)) != 1:
							return fmt.Errorf("request settings = %v", rs)
						case ps["disableTools"] != true || ps["autoSyncTools"] != false:
							return fmt.Errorf("proxy settings = %v", ps)
						case !reflect.DeepEqual(s["metadata"], map[string]any{"team": "docs"}):
							return fmt.Errorf("metadata = %v", s["metadata"])
						}
						return nil
					}),
					func(*terraform.State) error {
						p := lastServerPatch(f)
						for _, k := range []string{"auth_settings", "request_settings", "status", "description", "logo_url", "metadata"} {
							if _, sent := p[k]; sent {
								return fmt.Errorf("name edit sent %s: %v", k, p)
							}
						}
						return nil
					},
				),
			},
			{Config: minimalServer(f, "Docs v2", ""), PlanOnly: true},
			{
				// Unpublished in the dashboard: still not managed.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.servers["docs"]["status"] = "draft"
				},
				Config:   minimalServer(f, "Docs v2", ""),
				PlanOnly: true,
			},
		},
	})
}

// Changing one auth attribute sends the sign-in without a client, so Willow
// keeps the client and secret it has.
func TestAccMcpServerAuthEditKeepsClient(t *testing.T) {
	f := newFakeWillow(t)
	dashboardServer(f)
	auth := func(scopes string) string {
		return fmt.Sprintf(`auth = { type = "proxy-oauth", client_id = "dash-client", scopes = [%s] }`, scopes)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				ResourceName:  "willow_mcp_server.docs",
				Config:        minimalServer(f, "Docs", auth(`"read"`)),
				ImportState:   true,
				ImportStateId: "docs",
				// Only proves the import works; the next step applies.
				ImportStatePersist: true,
			},
			{
				Config: minimalServer(f, "Docs", auth(`"read"`)),
				Check: storedServer(f, "docs", func(s map[string]any) error {
					a := s["auth_settings"].(map[string]any)
					if a["clientSecret"] != "dash-secret" || a["client"] == nil || !reflect.DeepEqual(a["scopes"], []any{"read"}) {
						return fmt.Errorf("auth = %v", a)
					}
					if _, sent := lastServerPatchLocked(f)["auth_settings"].(map[string]any)["client"]; sent {
						return fmt.Errorf("sent a client: %v", lastServerPatchLocked(f))
					}
					return nil
				}),
			},
		},
	})
}

func TestAccMcpServerExplicitClears(t *testing.T) {
	f := newFakeWillow(t)
	dashboardServer(f)
	clears := `
  description = ""
  logo_url    = ""
  headers     = {}
  metadata    = jsonencode({})
  auth        = { type = "none" }
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				ResourceName:       "willow_mcp_server.docs",
				Config:             minimalServer(f, "Docs", clears),
				ImportState:        true,
				ImportStateId:      "docs",
				ImportStatePersist: true,
			},
			{
				Config: minimalServer(f, "Docs", clears),
				Check: storedServer(f, "docs", func(s map[string]any) error {
					rs := s["request_settings"].(map[string]any)
					a := s["auth_settings"].(map[string]any)
					switch {
					case s["description"] != "" || s["logo_url"] != "":
						return fmt.Errorf("description=%v logo_url=%v", s["description"], s["logo_url"])
					case len(rs["headers"].([]any)) != 0:
						return fmt.Errorf("headers = %v", rs["headers"])
					case a["authType"] != "none" || a["clientSecret"] != nil:
						return fmt.Errorf("auth = %v", a)
					case !reflect.DeepEqual(s["metadata"], map[string]any{}):
						return fmt.Errorf("metadata = %v", s["metadata"])
					}
					return nil
				}),
			},
			{Config: minimalServer(f, "Docs", clears), PlanOnly: true},
		},
	})
}

// Publishing applies the whole draft, so Willow refuses an edit while someone
// else's draft is pending rather than publish it with Terraform's change.
func TestAccMcpServerPendingDashboardDraft(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: minimalServer(f, "Docs", `status = "active"`)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.servers["docs"]["draft"] = map[string]any{"description": "unreviewed"}
				},
				Config:      minimalServer(f, "Docs v2", `status = "active"`),
				ExpectError: regexpMust(`unpublished changes`),
			},
			{
				// Metadata applies live, so it doesn't publish the pending draft.
				Config: minimalServer(f, "Docs", "status = \"active\"\n  metadata = jsonencode({ team = \"docs\" })"),
				Check: storedServer(f, "docs", func(s map[string]any) error {
					if p := lastServerPatchLocked(f); p["publish"] == true || p["metadata"] == nil {
						return fmt.Errorf("metadata edit sent %v", p)
					}
					if s["draft"] == nil {
						return fmt.Errorf("pending draft was published")
					}
					if m, _ := s["metadata"].(map[string]any); m["team"] != "docs" {
						return fmt.Errorf("metadata = %v", s["metadata"])
					}
					return nil
				}),
			},
			{
				// A change that isn't content still applies.
				Config: minimalServer(f, "Docs", "status = \"draft\"\n  metadata = jsonencode({ team = \"docs\" })"),
				Check: storedServer(f, "docs", func(s map[string]any) error {
					if s["status"] != "draft" {
						return fmt.Errorf("status = %v", s["status"])
					}
					if p := lastServerPatchLocked(f); p["publish"] == true {
						return fmt.Errorf("status change published: %v", p)
					}
					return nil
				}),
			},
		},
	})
}

func TestAccMcpServerCustomSettingsNeedCustomServer(t *testing.T) {
	f := newFakeWillow(t)
	config := strings.Replace(fmt.Sprintf(connectorCreateConfig, `auth = { type = "none" }`), "connector =", "disable_tools = true\n  connector =", 1)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      providerBlock(f) + config,
			ExpectError: regexpMust(`disable_tools applies only to a custom server`),
		}},
	})
}
