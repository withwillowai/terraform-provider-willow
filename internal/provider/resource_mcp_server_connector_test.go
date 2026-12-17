package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const connectorConfig = `
resource "willow_mcp_server" "k8s" {
  slug        = "kubernetes"
  name        = "K8s"
  description = "Kubernetes"
  settings = {
    clusterUrl = "https://k8s.example.com"
    ca         = "-----BEGIN CERTIFICATE-----"
  }
  auth = {
    type    = "apiKey"
    %s
  }
}

import {
  to = willow_mcp_server.k8s
  id = "kubernetes"
}
`

func TestAccMcpServerConnectorAPIKey(t *testing.T) {
	f := newFakeWillow(t)
	f.servers["kubernetes"] = map[string]any{
		"id": newID(), "slug": "kubernetes", "name": "K8s", "description": "Kubernetes",
		"status": "active", "connector_id": "kubernetes", "mcp_proxy": nil,
		"auth_settings": map[string]any{"authType": "apiKey", "apiKey": "dashboard-key"},
		"request_settings": map[string]any{
			"headers":  []any{},
			"settings": map[string]any{"clusterUrl": "https://k8s.example.com", "ca": "-----BEGIN CERTIFICATE-----"},
		},
	}
	stored := func(check func(s map[string]any, auth map[string]any) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			s := f.servers["kubernetes"]
			auth, _ := s["auth_settings"].(map[string]any)
			return check(s, auth)
		}
	}
	key := func(want string) resource.TestCheckFunc {
		return stored(func(_ map[string]any, auth map[string]any) error {
			if auth["apiKey"] != want {
				return fmt.Errorf("stored apiKey = %v, want %s", auth["apiKey"], want)
			}
			return nil
		})
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + fmt.Sprintf(connectorConfig, `api_key = "token-1"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.k8s", "connector", "kubernetes"),
					resource.TestCheckNoResourceAttr("willow_mcp_server.k8s", "config"),
					key("token-1"),
					stored(func(s map[string]any, _ map[string]any) error {
						rs := s["request_settings"].(map[string]any)
						if _, ok := rs["proxySettings"]; ok {
							return fmt.Errorf("proxy settings sent to a connector server: %v", rs["proxySettings"])
						}
						if s["mcp_proxy"] != nil {
							return fmt.Errorf("mcp_proxy sent to a connector server: %v", s["mcp_proxy"])
						}
						if s["managed_by"] != "terraform" {
							return fmt.Errorf("managed_by = %v", s["managed_by"])
						}
						return nil
					}),
				),
			},
			{
				// Willow never returns the key, so an unchanged key plans nothing.
				Config:   providerBlock(f) + fmt.Sprintf(connectorConfig, `api_key = "token-1"`),
				PlanOnly: true,
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(connectorConfig, `api_key = "token-2"`),
				Check:  key("token-2"),
			},
			{
				// Left out, Willow keeps the stored key.
				Config: providerBlock(f) + fmt.Sprintf(connectorConfig, `api_key_reset_deadline = "2027-06-01"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					key("token-2"),
					resource.TestCheckResourceAttr("willow_mcp_server.k8s", "auth.api_key_reset_deadline", "2027-06-01"),
				),
			},
		},
	})
}

func TestAccMcpServerCreateNeedsConfig(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(f) + `
resource "willow_mcp_server" "x" {
  slug = "x"
  name = "X"
}
`,
			ExpectError: regexpMust("config is required to create an MCP server"),
		}},
	})
}

const connectorCreateConfig = `
resource "willow_mcp_server" "eu" {
  slug      = "kubernetes-eu"
  name      = "K8s EU"
  connector = "kubernetes"
  settings  = { clusterUrl = "https://eu.example.com", ca = "PEM" }
  %s
}
`

func TestAccMcpServerConnectorCreate(t *testing.T) {
	f := newFakeWillow(t)
	auth := `auth = { type = "apiKey", api_key = "token-1" }`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + fmt.Sprintf(connectorCreateConfig, auth),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.eu", "connector", "kubernetes"),
					resource.TestCheckNoResourceAttr("willow_mcp_server.eu", "base_url"),
					resource.TestCheckResourceAttr("willow_mcp_server.eu", "logo_url", "kubernetes.svg"),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						s := f.servers["kubernetes-eu"]
						if s["connector_id"] != "kubernetes" || s["logo_url"] != "kubernetes.svg" || s["mcp_proxy"] != nil {
							return fmt.Errorf("stored connector_id=%v logo_url=%v mcp_proxy=%v", s["connector_id"], s["logo_url"], s["mcp_proxy"])
						}
						return nil
					},
				),
			},
			{Config: providerBlock(f) + fmt.Sprintf(connectorCreateConfig, auth), PlanOnly: true},
		},
	})
}

func TestAccMcpServerConnectorValidation(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      providerBlock(f) + fmt.Sprintf(connectorCreateConfig, ""),
				ExpectError: regexpMust("Missing auth"),
			},
			{
				Config:      providerBlock(f) + fmt.Sprintf(connectorCreateConfig, `config = jsonencode({ url = "https://x" })`+"\n"+`auth = { type = "none" }`),
				ExpectError: regexpMust("Conflicting MCP server settings"),
			},
		},
	})
}
