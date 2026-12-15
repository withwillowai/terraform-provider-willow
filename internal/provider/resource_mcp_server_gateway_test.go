package provider

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const snowflakeConfig = `
resource "willow_mcp_server" "snowflake" {
  slug   = "snowflake"
  name   = "Snowflake"
  config = jsonencode({ url = "https://acme.snowflakecomputing.com/api/v2/databases/db/schemas/s/mcp-servers/m" })
  auth = {
    type      = "proxy-oauth"
    client_id = "snowflake-client"
    auth_url  = "https://acme.snowflakecomputing.com/oauth/authorize"
    token_url = "https://acme.snowflakecomputing.com/oauth/token-request"
    client    = jsonencode({ client_secret = "s3cret" })
    %s
  }
  %s
}
`

func addExternalGateways(f *fakeWillow, ids ...string) {
	for _, id := range ids {
		f.gateways = append(f.gateways, map[string]any{"id": id, "type": "external"})
	}
}

// storedServer checks the server as the fake Willow holds it.
func storedServer(f *fakeWillow, slug string, check func(s map[string]any) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		s, ok := f.servers[slug]
		if !ok {
			return fmt.Errorf("no server %q", slug)
		}
		return check(s)
	}
}

func storedScopes(f *fakeWillow, want ...string) resource.TestCheckFunc {
	return storedServer(f, "snowflake", func(s map[string]any) error {
		auth, _ := s["auth_settings"].(map[string]any)
		got := []string{}
		if raw, ok := auth["scopes"].([]any); ok {
			for _, v := range raw {
				got = append(got, v.(string))
			}
		}
		if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			return fmt.Errorf("stored scopes = %v, want %v", got, want)
		}
		return nil
	})
}

func storedGateway(f *fakeWillow, gatewayID any, oauthOnGateway bool) resource.TestCheckFunc {
	return storedServer(f, "snowflake", func(s map[string]any) error {
		if s["gateway_id"] != gatewayID || s["oauth_on_gateway"] != oauthOnGateway {
			return fmt.Errorf("stored gateway_id=%v oauth_on_gateway=%v, want %v %v",
				s["gateway_id"], s["oauth_on_gateway"], gatewayID, oauthOnGateway)
		}
		return nil
	})
}

func TestAccMcpServerScopesAndGateway(t *testing.T) {
	f := newFakeWillow(t)
	addExternalGateways(f, "gw_prod", "gw_nonprod")
	scopes := func(s ...string) string {
		out := "scopes = ["
		for i, v := range s {
			if i > 0 {
				out += ", "
			}
			out += fmt.Sprintf("%q", v)
		}
		return out + "]"
	}
	onProd := "gateway_id = \"gw_prod\"\n  oauth_on_gateway = true"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, scopes("session:role:ANALYST"), onProd),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "auth.scopes.0", "session:role:ANALYST"),
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "gateway_id", "gw_prod"),
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "oauth_on_gateway", "true"),
					storedScopes(f, "session:role:ANALYST"),
					storedGateway(f, "gw_prod", true),
				),
			},
			{
				Config:   providerBlock(f) + fmt.Sprintf(snowflakeConfig, scopes("session:role:ANALYST"), onProd),
				PlanOnly: true,
			},
			{
				// A published server takes new scopes and drops OAuth on the gateway in place.
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig,
					scopes("session:role:ANALYST", "refresh_token"),
					"gateway_id = \"gw_prod\"\n  oauth_on_gateway = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.snowflake", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					storedScopes(f, "session:role:ANALYST", "refresh_token"),
					storedGateway(f, "gw_prod", false),
				),
			},
			{
				// Left out, both keep what the server has.
				Config:   providerBlock(f) + fmt.Sprintf(snowflakeConfig, scopes("session:role:ANALYST", "refresh_token"), ""),
				PlanOnly: true,
			},
			{
				// Left out, scopes keep what the server has, through an update of another field.
				Config: providerBlock(f) + fmt.Sprintf(strings.Replace(snowflakeConfig, `name   = "Snowflake"`, `name   = "Snowflake 2"`, 1), "", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "auth.scopes.#", "2"),
					storedScopes(f, "session:role:ANALYST", "refresh_token"),
					storedGateway(f, "gw_prod", false),
				),
			},
			{
				// [] clears them.
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "scopes = []", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "auth.scopes.#", "0"),
					storedScopes(f),
				),
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "", "gateway_id = \"gw_nonprod\""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.snowflake", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: storedGateway(f, "gw_nonprod", false),
			},
		},
	})
}

func TestAccMcpServerEmptyScopes(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "scopes = []", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "auth.scopes.#", "0"),
					resource.TestCheckNoResourceAttr("willow_mcp_server.snowflake", "gateway_id"),
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "oauth_on_gateway", "false"),
				),
			},
			{Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "scopes = []", ""), PlanOnly: true},
		},
	})
}

// A server pinned in the dashboard keeps its gateway when imported into a
// configuration that leaves gateway_id out.
func TestAccMcpServerImportKeepsGateway(t *testing.T) {
	f := newFakeWillow(t)
	addExternalGateways(f, "gw_prod")
	id := newID()
	f.servers["snowflake"] = map[string]any{
		"id": id, "slug": "snowflake", "name": "Snowflake", "description": "", "status": "active",
		"connector_id": "proxy-mcp",
		"mcp_proxy":    prettify(`{"url":"https://acme.snowflakecomputing.com/api/v2/databases/db/schemas/s/mcp-servers/m"}`),
		"auth_settings": map[string]any{
			"authType": "proxy-oauth", "clientId": "snowflake-client",
			"authUrl":  "https://acme.snowflakecomputing.com/oauth/authorize",
			"tokenUrl": "https://acme.snowflakecomputing.com/oauth/token-request",
			"scopes":   []any{"session:role:ANALYST"},
		},
		"request_settings": map[string]any{"headers": []any{}, "proxySettings": map[string]any{"autoSyncTools": true}},
		"gateway_id":       "gw_prod", "oauth_on_gateway": true,
	}
	config := providerBlock(f) + fmt.Sprintf(snowflakeConfig, `scopes = ["session:role:ANALYST"]`, "") + `
import {
  to = willow_mcp_server.snowflake
  id = "snowflake"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "id", id),
				resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "gateway_id", "gw_prod"),
				storedGateway(f, "gw_prod", true),
				storedScopes(f, "session:role:ANALYST"),
			),
		}},
	})
}

// Scopes set in the dashboard stay when the configuration leaves them out,
// as after upgrading from a provider that didn't read them.
func TestAccMcpServerKeepsDashboardScopes(t *testing.T) {
	f := newFakeWillow(t)
	f.servers["snowflake"] = map[string]any{
		"id": newID(), "slug": "snowflake", "name": "Snowflake", "description": "", "status": "active",
		"connector_id": "proxy-mcp",
		"mcp_proxy":    prettify(`{"url":"https://acme.snowflakecomputing.com/api/v2/databases/db/schemas/s/mcp-servers/m"}`),
		"auth_settings": map[string]any{
			"authType": "proxy-oauth", "clientId": "snowflake-client",
			"authUrl":  "https://acme.snowflakecomputing.com/oauth/authorize",
			"tokenUrl": "https://acme.snowflakecomputing.com/oauth/token-request",
			"scopes":   []any{"session:role:ANALYST"},
		},
		"request_settings": map[string]any{"headers": []any{}, "proxySettings": map[string]any{"autoSyncTools": true}},
		"gateway_id":       nil, "oauth_on_gateway": false,
	}
	config := providerBlock(f) + fmt.Sprintf(snowflakeConfig, "", "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config + `
import {
  to = willow_mcp_server.snowflake
  id = "snowflake"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("willow_mcp_server.snowflake", "auth.scopes.0", "session:role:ANALYST"),
					storedScopes(f, "session:role:ANALYST"),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// Naming the default gateway a server already runs on pins it in place, even
// once published.
func TestAccMcpServerPinsDefaultGatewayInPlace(t *testing.T) {
	f := newFakeWillow(t)
	addExternalGateways(f, "gw_prod")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "", ""),
				Check:  storedGateway(f, nil, false),
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "", `gateway_id = "gw_home"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.snowflake", plancheck.ResourceActionUpdate),
					},
				},
				Check: storedGateway(f, "gw_home", false),
			},
			{
				Config: providerBlock(f) + fmt.Sprintf(snowflakeConfig, "", `gateway_id = "gw_prod"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_mcp_server.snowflake", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: storedGateway(f, "gw_prod", false),
			},
		},
	})
}

func TestAccMcpServerScopesNeedProxyOAuth(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(f) + `
resource "willow_mcp_server" "x" {
  slug   = "x"
  name   = "X"
  config = jsonencode({ url = "https://x" })
  auth   = { type = "proxy-passthrough", scopes = ["read"] }
}
`,
			ExpectError: regexpMust("Scopes need proxy-oauth"),
		}},
	})
}
