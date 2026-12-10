package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                = &policyUserResource{}
	_ resource.ResourceWithConfigure   = &policyUserResource{}
	_ resource.ResourceWithImportState = &policyUserResource{}
)

// policyUserResource is one user of an MCP server, skill or plugin policy.
// It never owns the policy, so the Policies page keeps managing the rest.
type policyUserResource struct{ client *client.Client }

func NewPolicyUserResource() resource.Resource { return &policyUserResource{} }

func (r *policyUserResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_policy_user"
}

func (r *policyUserResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "Adds one user to the people an MCP server, skill or plugin policy applies to, without managing the policy itself. " +
			"The policy's groups, other users, targets and action are left alone, and destroying it only removes this user. " +
			"Other policies are not affected, even ones that had the same people. " +
			"Requires an organization that manages its rules as policies.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "`<policy_id>/<email>`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"policy_id": schema.StringAttribute{
				Required:      true,
				Description:   "ID of the policy, usually from the willow_policy data source.",
				PlanModifiers: replace,
				Validators:    []validator.String{stringvalidator.RegexMatches(uuidPattern, "must be a UUID")},
			},
			"email": schema.StringAttribute{
				Required:      true,
				Description:   "Email of a user in the organization.",
				PlanModifiers: replace,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (r *policyUserResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *policyUserResource) ids(ctx context.Context, src attributeGetter) (string, string, bool) {
	var policyID, email string
	diags := src.GetAttribute(ctx, path.Root("policy_id"), &policyID)
	diags.Append(src.GetAttribute(ctx, path.Root("email"), &email)...)
	return policyID, email, !diags.HasError()
}

func (r *policyUserResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	policyID, email, ok := r.ids(ctx, req.Plan)
	if !ok {
		resp.Diagnostics.AddError("Reading the plan failed", "policy_id and email are required")
		return
	}
	if err := r.client.AddPolicyUser(ctx, policyID, email); err != nil {
		resp.Diagnostics.AddError("Adding the user to the policy failed", err.Error())
		return
	}
	resp.State.Raw = req.Plan.Raw
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), policyID+"/"+email)...)
}

func (r *policyUserResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	policyID, email, ok := r.ids(ctx, req.State)
	if !ok {
		resp.Diagnostics.AddError("Reading the state failed", "policy_id and email are missing")
		return
	}
	has, err := r.client.HasPolicyUser(ctx, policyID, email)
	if err != nil {
		resp.Diagnostics.AddError("Reading the policy failed", err.Error())
		return
	}
	if !has {
		resp.State.RemoveResource(ctx)
	}
}

// Update never runs: every attribute forces a replacement.
func (r *policyUserResource) Update(_ context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.State.Raw = req.Plan.Raw
}

func (r *policyUserResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	policyID, email, ok := r.ids(ctx, req.State)
	if !ok {
		resp.Diagnostics.AddError("Reading the state failed", "policy_id and email are missing")
		return
	}
	if err := r.client.RemovePolicyUser(ctx, policyID, email); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Removing the user from the policy failed", err.Error())
	}
}

// ImportState accepts `<policy_id>/<email>`.
func (r *policyUserResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	policyID, email, ok := strings.Cut(req.ID, "/")
	if !ok || !uuidPattern.MatchString(policyID) || email == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected <policy_id>/<email>, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("policy_id"), policyID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), email)...)
}
