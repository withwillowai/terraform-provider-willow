package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	acc "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

const guardConfig = `
resource "willow_guard" "keys" {
  slug   = "no-keys"
  name   = "No keys"
  checks = jsonencode([{
    id        = "aws-key"
    type      = "regex"
    certainty = 10
    config    = { pattern = "AKIA[0-9A-Z]{16}" }
  }])
  %s
}
`

func guardServer(f *fakeWillow, extra string) string {
	return providerBlock(f) + fmt.Sprintf(guardConfig, extra)
}

func storedGuard(f *fakeWillow, check func(g map[string]any) error) acc.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, g := range f.guards {
			if g["slug"] == "no-keys" {
				return check(g)
			}
		}
		return fmt.Errorf("no guard no-keys")
	}
}

func editGuard(f *fakeWillow, edit func(g map[string]any)) func() {
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, g := range f.guards {
			if g["slug"] == "no-keys" {
				edit(g)
			}
		}
	}
}

// A guard created without a scope runs in every runtime surface, not only
// the MCP gateway; settings left out keep what the dashboard sets.
func TestAccGuardDefaultsAndKeptSettings(t *testing.T) {
	f := newFakeWillow(t)
	acc.UnitTest(t, acc.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []acc.TestStep{
			{
				Config: guardServer(f, ""),
				Check: acc.ComposeAggregateTestCheckFunc(
					acc.TestCheckResourceAttr("willow_guard.keys", "scope", "runtime"),
					acc.TestCheckResourceAttr("willow_guard.keys", "status", "active"),
					acc.TestCheckResourceAttr("willow_guard.keys", "action", "block"),
					storedGuard(f, func(g map[string]any) error {
						if g["scope"] != "runtime" || g["status"] != "active" {
							return fmt.Errorf("stored scope=%v status=%v", g["scope"], g["status"])
						}
						return nil
					}),
				),
			},
			{
				PreConfig: editGuard(f, func(g map[string]any) {
					g["action"], g["threshold"], g["message"], g["status"] = "warn", "3", "Careful", "draft"
				}),
				Config:   guardServer(f, ""),
				PlanOnly: true,
			},
			{
				Config: guardServer(f, `description = "Blocks AWS keys"`),
				Check: storedGuard(f, func(g map[string]any) error {
					if g["action"] != "warn" || g["threshold"] != "3" || g["message"] != "Careful" || g["status"] != "draft" {
						return fmt.Errorf("stored action=%v threshold=%v message=%v status=%v", g["action"], g["threshold"], g["message"], g["status"])
					}
					p := f.guardPatches[len(f.guardPatches)-1]
					if len(p) != 2 || p["description"] != "Blocks AWS keys" {
						return fmt.Errorf("description edit sent %v", p)
					}
					return nil
				}),
			},
			{
				Config: guardServer(f, `message = ""`),
				Check: storedGuard(f, func(g map[string]any) error {
					if g["message"] != "" {
						return fmt.Errorf("stored message = %v", g["message"])
					}
					return nil
				}),
			},
			{Config: guardServer(f, `message = ""`), PlanOnly: true},
		},
	})
}

// A check disabled or loosened in the dashboard weakens the guard, so the
// plan shows it even though the configuration never mentions those fields.
func TestAccGuardShowsWeakenedChecks(t *testing.T) {
	f := newFakeWillow(t)
	check := func(field string, value any) func() {
		return editGuard(f, func(g map[string]any) {
			c := g["checks"].([]any)[0].(map[string]any)
			if field == "disabled" {
				c[field] = value
				return
			}
			c["config"].(map[string]any)[field] = value
		})
	}
	acc.UnitTest(t, acc.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []acc.TestStep{
			{Config: guardServer(f, "")},
			{
				// Fields Willow derives itself are not changes.
				PreConfig: editGuard(f, func(g map[string]any) {
					g["checks"].([]any)[0].(map[string]any)["modified"] = true
				}),
				Config:   guardServer(f, ""),
				PlanOnly: true,
			},
			{PreConfig: check("disabled", true), Config: guardServer(f, ""), PlanOnly: true, ExpectNonEmptyPlan: true},
			{Config: guardServer(f, "")},
			{PreConfig: check("ignore_pattern", "AKIAEXAMPLE"), Config: guardServer(f, ""), PlanOnly: true, ExpectNonEmptyPlan: true},
			{
				Config: guardServer(f, ""),
				Check: storedGuard(f, func(g map[string]any) error {
					c := g["checks"].([]any)[0].(map[string]any)
					if c["disabled"] == true || c["config"].(map[string]any)["ignore_pattern"] != nil {
						return fmt.Errorf("stored check = %v", c)
					}
					return nil
				}),
			},
		},
	})
}

// Willow answers 400 for a guard that is already gone, as when it was deleted
// in the dashboard after the plan.
func TestGuardDeleteAlreadyGone(t *testing.T) {
	ctx := context.Background()
	f := newFakeWillow(t)
	c, err := client.New(f.srv.URL, fakeToken, "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &guardResource{client: c}
	var sch resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sch)
	state := tfsdk.State{Schema: sch.Schema}
	if d := state.Set(ctx, guardModel{ID: types.StringValue(newID())}); d.HasError() {
		t.Fatal(d)
	}
	resp := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("delete of a gone guard failed: %v", resp.Diagnostics)
	}
}
