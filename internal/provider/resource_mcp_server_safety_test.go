package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func plainServerConfig(f *fakeWillow, extra string) string {
	return providerBlock(f) + `
resource "willow_mcp_server" "s" {
  slug   = "s"
  name   = "S"
  config = jsonencode({ url = "https://s.example.com/mcp" })
  ` + extra + `
}
`
}

// An org without the tool auto-update beta stores no autoSyncTools, which
// Willow reads as off; an unrelated request-settings edit must not turn it on.
func TestAccMcpServerAutoSyncToolsMissingIsOff(t *testing.T) {
	f := newFakeWillow(t)
	f.serverNoAutoSyncDefault = true
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: plainServerConfig(f, ``),
				Check:  tfresource.TestCheckResourceAttr("willow_mcp_server.s", "auto_sync_tools", "false"),
			},
			{
				Config: plainServerConfig(f, `timeout_ms = 1000`),
				Check: storedServer(f, "s", func(s map[string]any) error {
					ps, _ := s["request_settings"].(map[string]any)["proxySettings"].(map[string]any)
					if ps["autoSyncTools"] == true {
						return fmt.Errorf("a timeout_ms edit turned tool sync on: %v", ps)
					}
					return nil
				}),
			},
		},
	})
}

// A secret connector setting typed in the dashboard stays out of state, and a
// later write keeps it.
func TestAccMcpServerDashboardSecretSettingKept(t *testing.T) {
	f := newFakeWillow(t)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{Config: plainServerConfig(f, ``)},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.servers["s"]["request_settings"].(map[string]any)["settings"] = map[string]any{
						"apiKey": "dashboard-secret-value", "region": "eu",
					}
				},
				Config: plainServerConfig(f, `timeout_ms = 1000`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						for k, v := range s.RootModule().Resources["willow_mcp_server.s"].Primary.Attributes {
							if strings.Contains(v, "dashboard-secret-value") {
								return fmt.Errorf("state %s holds the dashboard secret", k)
							}
						}
						return nil
					},
					tfresource.TestCheckResourceAttr("willow_mcp_server.s", "settings.region", "eu"),
					storedServer(f, "s", func(s map[string]any) error {
						settings, _ := s["request_settings"].(map[string]any)["settings"].(map[string]any)
						if settings["apiKey"] != "dashboard-secret-value" {
							return fmt.Errorf("the write changed the dashboard secret: %v", settings)
						}
						return nil
					}),
				),
			},
			{Config: plainServerConfig(f, `timeout_ms = 1000`), PlanOnly: true},
		},
	})
}

// config can hold credentials, so it never shows in a plan or in logs.
func TestMcpServerConfigIsSensitive(t *testing.T) {
	var resp resource.SchemaResponse
	NewMcpServerResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if !resp.Schema.Attributes["config"].(rschema.StringAttribute).Sensitive {
		t.Fatal("config can hold credentials but isn't sensitive")
	}
}

// A delete that fails after unpublishing leaves the server published.
func TestAccMcpServerFailedDeleteKeepsServerPublished(t *testing.T) {
	f := newFakeWillow(t)
	kept := plainServerConfig(f, ``)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{Config: plainServerConfig(f, `status = "active"`)},
			{Config: kept, PlanOnly: true},
			{
				PreConfig:   func() { f.failServerDelete = true },
				Config:      providerBlock(f),
				ExpectError: regexp.MustCompile(`Deleting MCP server failed`),
			},
			{
				PreConfig: func() { f.failServerDelete = false },
				Config:    kept,
				Check: storedServer(f, "s", func(s map[string]any) error {
					if s["status"] != "active" {
						return fmt.Errorf("after a failed delete the server is %v", s["status"])
					}
					return nil
				}),
			},
		},
	})
}
