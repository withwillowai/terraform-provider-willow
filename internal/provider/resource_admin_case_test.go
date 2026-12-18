package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func adminEmails(f *fakeWillow) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.admins {
		out = append(out, a["email"].(string))
	}
	return out
}

// An admin imported (or provisioned by SSO) as ann@acme.com and configured as
// Ann@acme.com is the same admin: no replace, and destroy removes it.
func TestAccAdminEmailCaseIsSameAdmin(t *testing.T) {
	f := newFakeWillow(t)
	f.admins = append(f.admins, map[string]any{"id": "adm_ann", "name": "Ann", "email": "ann@acme.com", "role": "owner", "role_id": nil})
	config := providerBlock(f) + `
resource "willow_admin_user" "ann" {
  name        = "Ann"
  email       = "Ann@acme.com"
  role        = "owner"
  send_invite = false
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, ResourceName: "willow_admin_user.ann", ImportState: true, ImportStateId: "ann@acme.com", ImportStatePersist: true},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("willow_admin_user.ann", plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckResourceAttr("willow_admin_user.ann", "id", "adm_ann"),
			},
			{Config: config, PlanOnly: true},
		},
		CheckDestroy: func(*terraform.State) error {
			for _, e := range adminEmails(f) {
				if e == "ann@acme.com" {
					return fmt.Errorf("destroy reported success but ann@acme.com is still an admin")
				}
			}
			return nil
		},
	})
}

// Creating Dana@acme.com when dana@acme.com is an admin would add a second
// admin row for the same person; the provider refuses and says to import.
func TestAccAdminCreateRefusesExistingEmailInOtherCase(t *testing.T) {
	f := newFakeWillow(t)
	f.admins = append(f.admins, map[string]any{"id": "adm_dana", "name": "Dana", "email": "dana@acme.com", "role": "readonly", "role_id": nil})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(f) + `
resource "willow_admin_user" "dana" {
  name        = "Dana"
  email       = "Dana@acme.com"
  role        = "it"
  send_invite = false
}
`,
				ExpectError: regexp.MustCompile(`Admin already exists`),
			},
			{
				PreConfig: func() {
					if got := adminEmails(f); len(got) != 2 { // the fake's owner and dana
						t.Errorf("admins = %v", got)
					}
				},
				Config:   providerBlock(f),
				PlanOnly: true,
			},
		},
	})
}

// Willow trims names, and keeps an empty role description: neither makes the
// create inconsistent, which would taint and recreate the admin or role.
func TestAccAdminAndRoleNamesAsWillowStoresThem(t *testing.T) {
	f := newFakeWillow(t)
	config := providerBlock(f) + `
resource "willow_admin_role" "ops" {
  name        = "Ops "
  description = ""
  scopes      = ["integrations:read"]
}

resource "willow_admin_user" "ann" {
  name        = "Ann "
  email       = "ann@acme.com"
  role_id     = willow_admin_role.ops.id
  send_invite = false
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{Config: config, PlanOnly: true},
		},
	})
}
