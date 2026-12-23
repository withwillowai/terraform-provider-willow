package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/withwillowai/terraform-provider-willow/internal/client"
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

// A dashboard secret saved in state before Willow masked it must not overwrite
// one rotated since, and the next update takes it out of state.
func TestAccMcpServerStaleSecretSettingNotSent(t *testing.T) {
	f := newFakeWillow(t)
	f.plainSettings = true
	setSettings := func(apiKey, region string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.servers["s"]["request_settings"].(map[string]any)["settings"] = map[string]any{"apiKey": apiKey, "region": region}
	}
	stored := func(apiKey, region string) tfresource.TestCheckFunc {
		return storedServer(f, "s", func(s map[string]any) error {
			settings, _ := s["request_settings"].(map[string]any)["settings"].(map[string]any)
			if settings["apiKey"] != apiKey || settings["region"] != region {
				return fmt.Errorf("stored settings = %v, want %s and %s", settings, apiKey, region)
			}
			return nil
		})
	}
	const apiKey = "settings.apiKey"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{Config: plainServerConfig(f, ``)},
			{
				PreConfig: func() { setSettings("old-key", "eu") },
				Config:    plainServerConfig(f, `timeout_ms = 500`),
				Check:     tfresource.TestCheckResourceAttr("willow_mcp_server.s", apiKey, "old-key"),
			},
			{
				PreConfig: func() { f.plainSettings = false },
				Config:    plainServerConfig(f, `timeout_ms = 500`),
				PlanOnly:  true,
			},
			{
				PreConfig: func() { setSettings("rotated-key", "us") },
				Config:    plainServerConfig(f, `timeout_ms = 1000`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					stored("rotated-key", "us"),
					tfresource.TestCheckResourceAttr("willow_mcp_server.s", apiKey, client.MaskedHeaderValue),
					tfresource.TestCheckResourceAttr("willow_mcp_server.s", "settings.region", "us"),
				),
			},
			{Config: plainServerConfig(f, `timeout_ms = 1000`), PlanOnly: true},
			// A secret the configuration sets is still written and kept in state.
			{
				Config: plainServerConfig(f, `settings = { apiKey = "tf-key", region = "us" }`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					stored("tf-key", "us"),
					tfresource.TestCheckResourceAttr("willow_mcp_server.s", apiKey, "tf-key"),
				),
			},
			// Handed back to the dashboard and rotated there, it isn't sent again.
			{
				PreConfig: func() { setSettings("dashboard-key", "us") },
				Config:    plainServerConfig(f, `timeout_ms = 2000`),
				Check:     stored("dashboard-key", "us"),
			},
		},
	})
}

// A header handed over to the dashboard, by removing it from the
// configuration, and rotated there is not overwritten with the old value.
func TestAccMcpServerStaleHeaderNotSent(t *testing.T) {
	f := newFakeWillow(t)
	stored := func(want string) tfresource.TestCheckFunc {
		return storedServer(f, "s", func(s map[string]any) error {
			hs, _ := s["request_settings"].(map[string]any)["headers"].([]any)
			if len(hs) != 1 || hs[0].(map[string]any)["value"] != want {
				return fmt.Errorf("stored headers = %v, want one with %s", hs, want)
			}
			return nil
		})
	}
	const header = "headers.X-Key"
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: plainServerConfig(f, `headers = { X-Key = "old-key" }`),
				Check:  tfresource.TestCheckResourceAttr("willow_mcp_server.s", header, "old-key"),
			},
			{Config: plainServerConfig(f, ``), PlanOnly: true},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.servers["s"]["request_settings"].(map[string]any)["headers"] = []any{map[string]any{"key": "X-Key", "value": "rotated-key"}}
				},
				Config: plainServerConfig(f, `timeout_ms = 1000`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					stored("rotated-key"),
					tfresource.TestCheckResourceAttr("willow_mcp_server.s", header, client.MaskedHeaderValue),
				),
			},
			{Config: plainServerConfig(f, `timeout_ms = 1000`), PlanOnly: true},
			// Configured again, it is written.
			{
				Config: plainServerConfig(f, `headers = { X-Key = "tf-key" }`),
				Check:  stored("tf-key"),
			},
			{Config: plainServerConfig(f, `headers = { X-Key = "tf-key" }`), PlanOnly: true},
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

// Unpublishing merges a pending dashboard draft into the server, so a delete
// stops before it: publishing again would release edits nobody published.
func TestAccMcpServerDeleteStopsOnPendingDraft(t *testing.T) {
	f := newFakeWillow(t)
	f.unpublishMergesDraft = true
	kept := plainServerConfig(f, `status = "active"`)
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{Config: kept},
			{
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.servers["s"]["draft"] = map[string]any{"description": "unreviewed"}
					f.failServerDelete = true
				},
				Config:      providerBlock(f),
				ExpectError: regexp.MustCompile(`has unpublished changes`),
			},
			{
				Config: kept,
				Check: storedServer(f, "s", func(s map[string]any) error {
					if s["status"] != "active" || s["description"] == "unreviewed" || s["draft"] == nil {
						return fmt.Errorf("status = %v, description = %v, draft = %v", s["status"], s["description"], s["draft"])
					}
					return nil
				}),
			},
			{
				// Discarded in the dashboard, the draft no longer blocks the delete.
				PreConfig: func() {
					f.mu.Lock()
					defer f.mu.Unlock()
					delete(f.servers["s"], "draft")
					f.failServerDelete = false
				},
				Config: providerBlock(f),
				Check: func(*terraform.State) error {
					f.mu.Lock()
					defer f.mu.Unlock()
					if _, ok := f.servers["s"]; ok {
						return fmt.Errorf("the server wasn't deleted")
					}
					return nil
				},
			},
		},
	})
}

// Ctrl-C during the delete cancels its context; the server is still published
// again.
func TestMcpServerInterruptedDeleteKeepsServerPublished(t *testing.T) {
	f := newFakeWillow(t)
	f.servers["s"] = map[string]any{"id": newID(), "slug": "s", "name": "S", "status": "active"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onServerDelete = cancel
	f.failServerDelete = true

	c, err := client.New(f.srv.URL, fakeToken, "")
	if err != nil {
		t.Fatal(err)
	}
	r := &mcpServerResource{client: c}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	state := tfsdk.State{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := state.SetAttribute(ctx, path.Root("slug"), "s"); diags.HasError() {
		t.Fatal(diags)
	}
	resp := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)

	if ctx.Err() == nil || !resp.Diagnostics.HasError() {
		t.Fatalf("the delete wasn't interrupted: %v", resp.Diagnostics)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.servers["s"]["status"] != "active" {
		t.Fatalf("after an interrupted delete the server is %v", f.servers["s"]["status"])
	}
}
