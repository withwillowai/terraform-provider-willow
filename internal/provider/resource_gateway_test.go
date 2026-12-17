package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func TestAccGatewayTwoDefaults(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + `
resource "willow_gateway" "a" {
  url     = "https://a.acme.com"
  default = true
}

resource "willow_gateway" "b" {
  url     = "https://b.acme.com"
  default = true
}
`,
				ExpectError: regexpMust(`Two default gateways`),
			},
		},
	})
}

// A replace plans the default gateway twice; it doesn't clash with itself.
func TestAccGatewayReplaceDefault(t *testing.T) {
	f := newFakeWillow(t)
	gateway := func(attrs string) string {
		return providerBlock(f) + `
resource "willow_gateway" "a" {
  default = true
  ` + attrs + `
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: gateway(`url = "https://a.acme.com"`)},
			{
				Config: gateway(`url = "https://a2.acme.com"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_gateway.a", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
			},
			{
				Config: gateway(`url = "https://a2.acme.com"
  isolated = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("willow_gateway.a", plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
			{Config: gateway(`tunnel = true`)},
		},
	})
}

func TestAccGatewayImportWillowHosted(t *testing.T) {
	f := newFakeWillow(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + `
import {
  to = willow_gateway.home
  id = "gw_home"
}

resource "willow_gateway" "home" {
  url = "https://home.example.com"
}
`,
				ExpectError: regexpMust(`Willow hosts this gateway`),
			},
		},
	})
}

// A URL written with a trailing slash or a blank label matches what Willow
// stores, on create and on import.
func TestAccGatewayStoredFormsAreClean(t *testing.T) {
	f := newFakeWillow(t)
	f.gateways = append(f.gateways, map[string]any{"id": "gw_edge", "type": "external", "value": "https://edge.acme.com", "label": ""})
	config := providerBlock(f) + `
resource "willow_gateway" "run" {
  url   = "https://run.acme.com/ "
  label = ""
}

import {
  to = willow_gateway.edge
  id = "gw_edge"
}

resource "willow_gateway" "edge" {
  url   = "https://edge.acme.com/"
  label = ""
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("willow_gateway.edge", plancheck.ResourceActionNoop),
					},
				},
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
