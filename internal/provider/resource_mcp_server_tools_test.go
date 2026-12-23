package provider

import (
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const disabledSearch = `tools = { search = { enabled = false } }`

// listTools makes the server list tools, as after Willow's first tool sync.
func listTools(f *fakeWillow, tools ...string) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.servers["docs"]["listed_tools"] = tools
	}
}

func storedTools(want map[string]any) func(map[string]any) error {
	return func(s map[string]any) error {
		if !reflect.DeepEqual(s["tool_settings"], want) {
			return fmt.Errorf("tool_settings = %v, want %v", s["tool_settings"], want)
		}
		return nil
	}
}

// A new server lists no tools yet: the apply must succeed, keep the server,
// and set the tools once they are there.
func TestAccMcpServerToolsOnNewServer(t *testing.T) {
	f := newFakeWillow(t)
	config := minimalServer(f, "Docs", disabledSearch)
	var id any
	sameServer := func(s map[string]any) error {
		if id == nil {
			id = s["id"]
		}
		if s["id"] != id {
			return fmt.Errorf("the server was replaced: %v, was %v", s["id"], id)
		}
		return nil
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ExpectNonEmptyPlan: true,
				Check:              storedServer(f, "docs", sameServer),
			},
			{
				Config:             config,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionUpdate),
				}},
				Check: storedServer(f, "docs", sameServer),
			},
			{
				PreConfig: listTools(f, "search", "write"),
				Config:    config,
				Check: resource.ComposeAggregateTestCheckFunc(
					storedServer(f, "docs", sameServer),
					storedServer(f, "docs", storedTools(map[string]any{"search": map[string]any{"enabled": false}})),
				),
			},
		},
	})
}

func TestAccMcpServerToolsUpdateAndRelease(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: minimalServer(f, "Docs", "")},
			{
				// An entry that sets nothing causes neither an error nor a diff.
				PreConfig: listTools(f, "search", "write"),
				Config: minimalServer(f, "Docs", `tools = {
    search = { force_approval = "none" }
    write  = { enabled = true, force_approval = "admin" }
    empty  = {}
  }`),
				Check: storedServer(f, "docs", storedTools(map[string]any{
					"search": map[string]any{"force_approval": nil},
					"write":  map[string]any{"enabled": true, "force_approval": "admin"},
				})),
			},
			{
				// A tool the server doesn't list doesn't fail the apply.
				Config:             minimalServer(f, "Docs", `tools = { typo = { enabled = false } }`),
				ExpectNonEmptyPlan: true,
				Check:              storedServer(f, "docs", storedTools(map[string]any{})),
			},
			{
				Config: minimalServer(f, "Docs", ""),
				Check:  storedServer(f, "docs", storedTools(map[string]any{})),
			},
		},
	})
}

// Setting the tools is a second call after the create; if it fails, the
// server isn't left behind for the next apply to trip over its slug.
func TestAccMcpServerToolsFailOnCreate(t *testing.T) {
	f := newFakeWillow(t)
	f.failToolSettings = true
	config := minimalServer(f, "Docs", `status = "active"
  `+disabledSearch)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Failed to set the tools.*creates it\s+again`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.failToolSettings = false
					if len(f.servers) != 0 {
						t.Errorf("%d servers left after the failed create", len(f.servers))
					}
				},
				Config:             config,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionCreate),
				}},
				Check: resource.TestCheckResourceAttr("willow_mcp_server.docs", "status", "active"),
			},
		},
	})
}

// If removing it fails too, the server is in state, so the next apply
// replaces it.
func TestAccMcpServerToolsFailOnCreateAndRemove(t *testing.T) {
	f := newFakeWillow(t)
	f.failToolSettings = true
	f.failServerDelete = true
	config := minimalServer(f, "Docs", `status = "active"
  `+disabledSearch)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Failed to set the tools.*next\s+apply\s+replaces\s+it`),
			},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.failToolSettings = false
					f.failServerDelete = false
				},
				Config:             config,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("willow_mcp_server.docs", plancheck.ResourceActionReplace),
				}},
				Check: resource.TestCheckResourceAttr("willow_mcp_server.docs", "status", "active"),
			},
		},
	})
}
