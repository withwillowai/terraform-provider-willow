package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

const identityScopeNote = "The API token needs the identity:write scope, which the all scope does not include."

var (
	_ resource.Resource                     = &adminUserResource{}
	_ resource.ResourceWithConfigure        = &adminUserResource{}
	_ resource.ResourceWithImportState      = &adminUserResource{}
	_ resource.ResourceWithConfigValidators = &adminUserResource{}
	_ resource.Resource                     = &adminRoleResource{}
	_ resource.ResourceWithConfigure        = &adminRoleResource{}
	_ resource.ResourceWithImportState      = &adminRoleResource{}
)

func NewAdminUserResource() resource.Resource { return &adminUserResource{} }

type adminUserResource struct{ client *client.Client }

type adminUserModel struct {
	ID         types.String `tfsdk:"id"`
	Email      types.String `tfsdk:"email"`
	Name       types.String `tfsdk:"name"`
	Role       types.String `tfsdk:"role"`
	RoleID     types.String `tfsdk:"role_id"`
	SendInvite types.Bool   `tfsdk:"send_invite"`
}

func (r *adminUserResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_admin_user"
}

func (r *adminUserResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A person who can sign in to the Willow console, with a built-in role or a custom willow_admin_role. " +
			"Willow refuses to delete or demote the last owner. " +
			identityScopeNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"email": schema.StringAttribute{
				Required: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !equalFoldValue(req.PlanValue, req.StateValue.ValueString())
					},
					"Changing the email, other than its case, replaces the admin.",
					"Changing the email, other than its case, replaces the admin.",
				)},
				Description: "Sign-in email. Willow matches it ignoring case. Changing it, other than its case, replaces the admin.",
			},
			"name": schema.StringAttribute{Required: true, Description: "Display name. Willow trims surrounding whitespace."},
			"role": schema.StringAttribute{
				Optional:    true,
				Validators:  []validator.String{stringvalidator.OneOf("owner", "security", "it", "readonly")},
				Description: "Built-in role: owner, security, it or readonly. Conflicts with role_id.",
			},
			"role_id": schema.StringAttribute{
				Optional:    true,
				Description: "ID of a custom willow_admin_role. Conflicts with role.",
			},
			"send_invite": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				Description: "Email the admin a link to set a password when they are created. Defaults to true; only used on create.",
			},
		},
	}
}

func (r *adminUserResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("role"), path.MatchRoot("role_id")),
	}
}

func (r *adminUserResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *adminUserResource) apply(a *client.Admin, m *adminUserModel) {
	m.ID = types.StringValue(a.ID)
	m.Email = types.StringValue(a.Email)
	m.Name = keepTrimmed(m.Name, &a.Name)
	m.Role = stringOrNull(a.Role)
	m.RoleID = stringOrNull(a.RoleID)
	if m.SendInvite.IsNull() || m.SendInvite.IsUnknown() {
		m.SendInvite = types.BoolValue(true)
	}
}

func (r *adminUserResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan adminUserModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Willow stores emails as given, so Dana@ would be a second admin
	// next to dana@.
	if existing, err := r.client.GetAdmin(ctx, plan.Email.ValueString()); err == nil {
		resp.Diagnostics.AddAttributeError(path.Root("email"), "Admin already exists",
			fmt.Sprintf("%s is already an admin (ID %s). Import it instead: terraform import <address> %s", existing.Email, existing.ID, existing.Email))
		return
	} else if !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Reading admins failed", err.Error())
		return
	}
	sendInvite := plan.SendInvite.ValueBool()
	created, err := r.client.CreateAdmin(ctx, client.AdminInput{
		Name:       plan.Name.ValueString(),
		Email:      plan.Email.ValueString(),
		Role:       stringPtr(plan.Role),
		RoleID:     stringPtr(plan.RoleID),
		SendInvite: &sendInvite,
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating admin failed", err.Error())
		return
	}
	email := plan.Email
	r.apply(created, &plan)
	plan.Email = email
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *adminUserResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state adminUserModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client.GetAdmin(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading admin failed", err.Error())
		return
	}
	configured := state.Email
	r.apply(a, &state)
	if !configured.IsNull() && equalFoldValue(configured, a.Email) {
		state.Email = configured
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *adminUserResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state adminUserModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetAdmin(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading admin failed", err.Error())
		return
	}
	if err := r.client.UpdateAdmin(ctx, client.AdminUpdate{
		Name:   plan.Name.ValueString(),
		Email:  current.Email,
		Role:   stringPtr(plan.Role),
		RoleID: stringPtr(plan.RoleID),
	}); err != nil {
		resp.Diagnostics.AddError("Updating admin failed", err.Error())
		return
	}
	updated, err := r.client.GetAdmin(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading updated admin failed", err.Error())
		return
	}
	email := plan.Email
	r.apply(updated, &plan)
	plan.Email = email
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *adminUserResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state adminUserModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Willow deletes by exact email, and answers success when none matches,
	// so delete by the email it has: state may differ in case.
	current, err := r.client.GetAdmin(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading admin before delete failed", err.Error())
		return
	}
	if err := r.client.DeleteAdmin(ctx, current.Email); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting admin failed", err.Error())
	}
}

// ImportState takes the admin's email or ID.
func (r *adminUserResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	a, err := r.client.GetAdmin(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Importing admin failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), a.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("send_invite"), true)...)
}

func NewAdminRoleResource() resource.Resource { return &adminRoleResource{} }

type adminRoleResource struct{ client *client.Client }

type adminRoleModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Scopes      types.Set    `tfsdk:"scopes"`
}

func (r *adminRoleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_admin_role"
}

func (r *adminRoleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A custom admin role: a named set of console permissions you assign with willow_admin_user.role_id. " +
			"A role still assigned to an admin can't be deleted. " + identityScopeNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name":        schema.StringAttribute{Required: true},
			"description": schema.StringAttribute{Optional: true},
			"scopes": schema.SetAttribute{
				ElementType: types.StringType, Required: true,
				Description: "Permissions such as integrations:read, guards:edit or admins:manage_roles. " +
					"See Admin Settings > Roles for the full list.",
			},
		},
	}
}

func (r *adminRoleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *adminRoleResource) input(ctx context.Context, m adminRoleModel) (client.AdminRoleInput, bool) {
	scopes, diags := stringsOfSet(ctx, m.Scopes)
	if diags.HasError() {
		return client.AdminRoleInput{}, false
	}
	return client.AdminRoleInput{Name: m.Name.ValueString(), Description: stringPtr(m.Description), Scopes: scopes}, true
}

func (r *adminRoleResource) apply(ctx context.Context, role *client.AdminRole, m *adminRoleModel) bool {
	m.ID = types.StringValue(role.ID)
	m.Name = keepTrimmed(m.Name, &role.Name)
	if role.Description != nil && *role.Description != "" {
		m.Description = keepTrimmed(m.Description, role.Description)
	} else if !isKnown(m.Description) || strings.TrimSpace(m.Description.ValueString()) != "" {
		m.Description = types.StringNull()
	}
	scopes, diags := setOfStrings(ctx, role.Scopes)
	m.Scopes = scopes
	return !diags.HasError()
}

func (r *adminRoleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan adminRoleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, ok := r.input(ctx, plan)
	if !ok {
		resp.Diagnostics.AddError("Invalid scopes", "scopes must be a set of strings")
		return
	}
	role, err := r.client.CreateAdminRole(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating admin role failed", err.Error())
		return
	}
	r.apply(ctx, role, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *adminRoleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state adminRoleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	role, err := r.client.GetAdminRole(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading admin role failed", err.Error())
		return
	}
	r.apply(ctx, role, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *adminRoleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state adminRoleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, ok := r.input(ctx, plan)
	if !ok {
		resp.Diagnostics.AddError("Invalid scopes", "scopes must be a set of strings")
		return
	}
	role, err := r.client.UpdateAdminRole(ctx, state.ID.ValueString(), in)
	if err != nil {
		resp.Diagnostics.AddError("Updating admin role failed", err.Error())
		return
	}
	r.apply(ctx, role, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *adminRoleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state adminRoleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteAdminRole(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting admin role failed", err.Error())
	}
}

// ImportState takes the role ID.
func (r *adminRoleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
