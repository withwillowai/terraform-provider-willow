package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func storedSetting(f *fakeWillow, path string, check func(s map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		return check(f.publicSettingRaw(path))
	}
}

const authPath = "/api/admin/settings/auth"

// Enforcement and oauth_config keys set in the dashboard survive a
// configuration that leaves them out.
func TestAccSSOKeepsWhatConfigLeavesOut(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[authPath] = map[string]any{
		"provider":    "okta",
		"enforce_sso": true,
		"oauth_config": map[string]any{
			"clientId": "cid", "clientSecret": "okta-secret-0123456789", "issuer": "https://acme.okta.com", "scope": "openid email groups",
		},
	}
	config := func(oauth string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "willow_sso" "this" {
  type         = "okta"
  oauth_config = jsonencode(%s)
}
`, oauth)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`{ clientId = "cid2" }`),
				Check: storedSetting(f, authPath, func(s map[string]any) error {
					oc := s["oauth_config"].(map[string]any)
					if s["enforce_sso"] != true || oc["clientId"] != "cid2" || oc["clientSecret"] != "okta-secret-0123456789" || oc["scope"] != "openid email groups" {
						return fmt.Errorf("stored auth = %v", s)
					}
					return nil
				}),
			},
			{Config: config(`{ clientId = "cid2" }`), PlanOnly: true},
			{
				Config: config(`{ clientId = "cid2", scope = null }`),
				Check: storedSetting(f, authPath, func(s map[string]any) error {
					if _, has := s["oauth_config"].(map[string]any)["scope"]; has {
						return fmt.Errorf("scope still stored: %v", s)
					}
					return nil
				}),
			},
			{Config: config(`{ clientId = "cid2", scope = null }`), PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error { return nil },
	})
}

const logPath = "/api/admin/settings/log-providers"

func TestAccLogProvidersRefuseUnseenRemoval(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[logPath] = map[string]any{"transports": []any{
		map[string]any{"type": "splunk", "host": "splunk.acme.com", "token": "splunk-token-0123456789", "anonymous": true, "events": []any{"tool_call"}},
	}}
	config := func(transport string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "willow_log_providers" "this" {
  transports = jsonencode([%s])
}
`, transport)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config(`{ type = "webhook", url = "https://hooks.acme.com" }`),
				ExpectError: regexpMust(`(?s)Log providers already set.*terraform import`),
			},
			{
				Config:             config(`{ type = "splunk", host = "splunk2.acme.com", token = "splunk-token-0123456789" }`),
				ResourceName:       "willow_log_providers.this",
				ImportState:        true,
				ImportStateId:      "log_providers",
				ImportStatePersist: true,
			},
			{
				Config: config(`{ type = "splunk", host = "splunk2.acme.com", token = "splunk-token-0123456789" }`),
				Check: storedSetting(f, logPath, func(s map[string]any) error {
					tr := s["transports"].([]any)[0].(map[string]any)
					if tr["host"] != "splunk2.acme.com" || tr["anonymous"] != true || tr["events"] == nil {
						return fmt.Errorf("stored transport = %v", tr)
					}
					return nil
				}),
			},
			{Config: config(`{ type = "splunk", host = "splunk2.acme.com", token = "splunk-token-0123456789" }`), PlanOnly: true},
		},
	})
}

const otlpPath = "/api/admin/settings/otlp-export"

func TestAccOTLPExportKeepsWhatConfigLeavesOut(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[otlpPath] = map[string]any{
		"enabled": true, "endpoint": "https://otel.acme.com", "api_key": nil,
		"headers": map[string]any{"CX-Application-Name": "willow"}, "forward_traces": true, "forward_metrics": false, "forward_logs": true,
	}
	config := providerBlock(f) + `
resource "willow_otlp_export" "this" {
  enabled  = true
  endpoint = "https://otel2.acme.com"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: storedSetting(f, otlpPath, func(s map[string]any) error {
					h, _ := s["headers"].(map[string]any)
					if h["CX-Application-Name"] != "willow" || s["forward_metrics"] != false {
						return fmt.Errorf("stored otlp = %v", s)
					}
					return nil
				}),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// Header values can be credentials, so the plan doesn't print them.
func TestOTLPHeadersAreSensitive(t *testing.T) {
	r := NewOTLPExportResource().(*settingResource[otlpExportModel])
	if !r.schema.Attributes["headers"].IsSensitive() {
		t.Fatal("headers is not sensitive")
	}
}

const aiPath = "/api/admin/settings/ai"

func TestAccAIProviderKeepsModelsForSameType(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[aiPath] = map[string]any{"provider": "openai", "api_key": "sk-0123456789abcdef", "fast_model": "gpt-fast", "long_model": "gpt-long"}
	config := func(typ string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "willow_ai_provider" "this" {
  type    = %q
  api_key = "sk-0123456789abcdef"
}
`, typ)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("openai"),
				Check: storedSetting(f, aiPath, func(s map[string]any) error {
					if s["fast_model"] != "gpt-fast" || s["long_model"] != "gpt-long" {
						return fmt.Errorf("stored ai = %v", s)
					}
					return nil
				}),
			},
			{
				Config: config("anthropic"),
				Check: storedSetting(f, aiPath, func(s map[string]any) error {
					if s["fast_model"] != nil {
						return fmt.Errorf("openai model carried to anthropic: %v", s)
					}
					return nil
				}),
			},
			{Config: config("anthropic"), PlanOnly: true},
		},
	})
}

// Stored fields come from the transport with the same destination, never from
// another one of the same type.
func TestAccLogProvidersKeepFieldsByDestination(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[logPath] = map[string]any{"transports": []any{
		map[string]any{"type": "splunk", "host": "splunk-a.acme.com", "token": "splunk-token-a-0123456789", "anonymous": true, "index": "audit", "events": []any{"tool_call"}},
		map[string]any{"type": "splunk", "host": "splunk-b.acme.com", "token": "splunk-token-b-0123456789"},
	}}
	config := func(transports string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "willow_log_providers" "this" {
  transports = jsonencode([%s])
}
`, transports)
	}
	b := `{ type = "splunk", host = "splunk-b.acme.com", token = "splunk-token-b-0123456789" }`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config(b),
				ResourceName:       "willow_log_providers.this",
				ImportState:        true,
				ImportStateId:      "log_providers",
				ImportStatePersist: true,
			},
			{
				Config: config(b),
				Check: storedSetting(f, logPath, func(s map[string]any) error {
					tr := s["transports"].([]any)
					got := tr[0].(map[string]any)
					if len(tr) != 1 || got["host"] != "splunk-b.acme.com" || got["anonymous"] != nil || got["index"] != nil || got["events"] != nil {
						return fmt.Errorf("stored transports = %v", tr)
					}
					return nil
				}),
			},
			{Config: config(b), PlanOnly: true},
		},
	})
}

// Moving to the built-in login turns enforcement off, as the dashboard does,
// and switching providers doesn't carry the old provider's oauth_config over.
func TestAccSSOTypeChange(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[authPath] = map[string]any{
		"provider":    "okta",
		"enforce_sso": true,
		"oauth_config": map[string]any{
			"clientId": "cid", "clientSecret": "okta-secret-0123456789", "issuer": "https://acme.okta.com",
		},
	}
	config := func(body string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "willow_sso" "this" {
  %s
}
`, body)
	}
	azure := "type = \"azure\"\n  oauth_config = jsonencode({ clientId = \"az\" })"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config(`type = "okta"`),
				ResourceName:       "willow_sso.this",
				ImportState:        true,
				ImportStateId:      "sso",
				ImportStatePersist: true,
			},
			{
				Config: config(azure),
				Check: storedSetting(f, authPath, func(s map[string]any) error {
					oc, _ := s["oauth_config"].(map[string]any)
					if s["provider"] != "azure" || oc["clientId"] != "az" || oc["issuer"] != nil || oc["clientSecret"] != nil {
						return fmt.Errorf("stored auth = %v", s)
					}
					return nil
				}),
			},
			{Config: config(azure), PlanOnly: true},
			{
				Config: config(`type = "default"`),
				Check: storedSetting(f, authPath, func(s map[string]any) error {
					if s["provider"] != "default" || s["enforce_sso"] != false {
						return fmt.Errorf("stored auth = %v", s)
					}
					return nil
				}),
			},
			{Config: config(`type = "default"`), PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error { return nil },
	})
}

// Switching SSO provider while enforced, with oauth_config left out, would
// enforce a provider with no settings: the plan stops and Willow keeps the
// working one. With the new provider's settings the switch goes through.
func TestAccSSOTypeChangeDoesNotLockOut(t *testing.T) {
	f := newFakeWillow(t)
	okta := map[string]any{"clientId": "cid", "clientSecret": "okta-secret-0123456789", "issuer": "https://acme.okta.com"}
	f.settings[authPath] = map[string]any{"provider": "okta", "enforce_sso": true, "oauth_config": okta}
	config := func(typ, extra string) string {
		return providerBlock(f) + `
resource "willow_sso" "this" {
  type = "` + typ + `"
  ` + extra + `
}
`
	}
	unchanged := storedSetting(f, authPath, func(s map[string]any) error {
		if s["provider"] != "okta" || s["enforce_sso"] != true {
			return fmt.Errorf("stored SSO changed: %v", s)
		}
		return nil
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("okta", ""), ResourceName: "willow_sso.this", ImportState: true, ImportStateId: "sso", ImportStatePersist: true},
			{Config: config("azure", ""), ExpectError: regexp.MustCompile(`SSO would lock admins out`)},
			{
				// The dashboard switched provider: applying the config's would
				// enforce it with no settings.
				PreConfig: func() {
					if err := unchanged(nil); err != nil {
						t.Error(err)
					}
					f.mu.Lock()
					defer f.mu.Unlock()
					f.settings[authPath] = map[string]any{"provider": "azure", "enforce_sso": true, "oauth_config": map[string]any{"clientId": "az"}}
				},
				Config:      config("okta", ""),
				ExpectError: regexp.MustCompile(`SSO would lock admins out`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.settings[authPath] = map[string]any{"provider": "okta", "enforce_sso": true, "oauth_config": okta}
				},
				Config:   config("okta", ""),
				PlanOnly: true,
			},
			{
				Config: config("azure", `oauth_config = jsonencode({ clientId = "az", clientSecret = "azure-secret-0123456789", tenantId = "t" })`),
				Check: storedSetting(f, authPath, func(s map[string]any) error {
					oc, _ := s["oauth_config"].(map[string]any)
					if s["provider"] != "azure" || s["enforce_sso"] != true || oc["clientId"] != "az" {
						return fmt.Errorf("stored SSO = %v", s)
					}
					return nil
				}),
			},
		},
		CheckDestroy: func(*terraform.State) error { return nil },
	})
}

// A type that is only known at apply isn't a provider switch yet, so the plan
// goes through. The apply still refuses a real switch to a provider with no
// settings.
func TestAccSSOTypeUnknownAtPlan(t *testing.T) {
	f := newFakeWillow(t)
	f.settings[authPath] = map[string]any{
		"provider": "okta", "enforce_sso": true,
		"oauth_config": map[string]any{"clientId": "cid", "issuer": "https://acme.okta.com"},
	}
	config := func(typ string) string {
		return providerBlock(f) + fmt.Sprintf(`
resource "terraform_data" "type" {
  input = %q
}

resource "willow_sso" "this" {
  type = terraform_data.type.output
}
`, typ)
	}
	oktaKept := storedSetting(f, authPath, func(s map[string]any) error {
		oc, _ := s["oauth_config"].(map[string]any)
		if s["provider"] != "okta" || s["enforce_sso"] != true || oc["clientId"] != "cid" {
			return fmt.Errorf("stored SSO = %v", s)
		}
		return nil
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             providerBlock(f) + "resource \"willow_sso\" \"this\" {\n  type = \"okta\"\n}\n",
				ResourceName:       "willow_sso.this",
				ImportState:        true,
				ImportStateId:      "sso",
				ImportStatePersist: true,
			},
			{Config: config("okta"), Check: oktaKept},
			{Config: config("okta"), PlanOnly: true},
			{Config: config("azure"), ExpectError: regexp.MustCompile(`switching to azure`)},
			{
				PreConfig: func() {
					if err := oktaKept(nil); err != nil {
						t.Error(err)
					}
				},
				Config: config("okta"),
				Check:  oktaKept,
			},
		},
		CheckDestroy: func(*terraform.State) error { return nil },
	})
}
