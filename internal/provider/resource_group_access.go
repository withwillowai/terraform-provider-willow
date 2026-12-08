package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                = &groupAccessResource{}
	_ resource.ResourceWithConfigure   = &groupAccessResource{}
	_ resource.ResourceWithImportState = &groupAccessResource{}
)

// groupAccessResource is one link between a group and an MCP server or
// toolkit. It never owns the group, so it works on groups that SCIM or the
// dashboard manage.
type groupAccessResource struct {
	client     *client.Client
	kind       client.GroupAccessKind
	typeSuffix string
	// memberAttr holds the server or toolkit ID; listAttr is the matching
	// authoritative list on willow_group.
	memberAttr string
	listAttr   string
	label      string
}

func NewGroupMcpServerResource() resource.Resource {
	return &groupAccessResource{
		kind:       client.GroupMcpServers,
		typeSuffix: "_group_mcp_server",
		memberAttr: "mcp_server_id",
		label:      "MCP server",
		listAttr:   "mcp_server_ids",
	}
}

func NewGroupToolkitResource() resource.Resource {
	return &groupAccessResource{
		kind:       client.GroupToolkits,
		typeSuffix: "_group_toolkit",
		memberAttr: "toolkit_id",
		label:      "toolkit",
		listAttr:   "toolkit_ids",
	}
}

func (r *groupAccessResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + r.typeSuffix
}

func (r *groupAccessResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	isUUID := []validator.String{stringvalidator.RegexMatches(uuidPattern, "must be a UUID")}
	resp.Schema = schema.Schema{
		Description: fmt.Sprintf("Gives one group access to one %[1]s, without managing the group itself. "+
			"Use it for groups provisioned through SCIM, or whenever the group is managed outside this configuration. "+
			"Other %[1]ss of the group are left alone, and destroying it only takes this %[1]s away. "+
			"Do not combine with %[2]s on a willow_group resource for the same group.", r.label, r.listAttr),
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   fmt.Sprintf("`<group_id>/<%s>`.", r.memberAttr),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"group_id": schema.StringAttribute{
				Required:      true,
				Description:   "ID of the group, usually from the willow_group data source.",
				PlanModifiers: replace,
				Validators:    isUUID,
			},
			r.memberAttr: schema.StringAttribute{
				Required:      true,
				Description:   fmt.Sprintf("ID of the %s.", r.label),
				PlanModifiers: replace,
				Validators:    isUUID,
			},
		},
	}
}

func (r *groupAccessResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

type attributeGetter interface {
	GetAttribute(ctx context.Context, p path.Path, target interface{}) diag.Diagnostics
}

func (r *groupAccessResource) ids(ctx context.Context, src attributeGetter) (string, string, diag.Diagnostics) {
	var groupID, memberID string
	diags := src.GetAttribute(ctx, path.Root("group_id"), &groupID)
	diags.Append(src.GetAttribute(ctx, path.Root(r.memberAttr), &memberID)...)
	return groupID, memberID, diags
}

func (r *groupAccessResource) members(g *client.Group) []string {
	if r.kind == client.GroupToolkits {
		return g.ToolkitIDs
	}
	return g.IntegrationIDs
}

func (r *groupAccessResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	groupID, memberID, diags := r.ids(ctx, req.Plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The API addresses groups by name, which SCIM may have changed.
	group, err := r.client.GetGroup(ctx, groupID)
	if err != nil {
		resp.Diagnostics.AddError("Reading group failed", err.Error())
		return
	}
	if err := r.client.AddGroupAccess(ctx, group.Name, r.kind, memberID); err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Giving the group the %s failed", r.label), err.Error())
		return
	}
	resp.State.Raw = req.Plan.Raw
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), groupID+"/"+memberID)...)
}

func (r *groupAccessResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	groupID, memberID, diags := r.ids(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.client.GetGroup(ctx, groupID)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading group failed", err.Error())
		return
	}
	if !slices.Contains(r.members(group), memberID) {
		resp.State.RemoveResource(ctx)
	}
}

// Update never runs: every attribute forces a replacement.
func (r *groupAccessResource) Update(_ context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.State.Raw = req.Plan.Raw
}

func (r *groupAccessResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	groupID, memberID, diags := r.ids(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.client.GetGroup(ctx, groupID)
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading group before delete failed", err.Error())
		return
	}
	if err := r.client.RemoveGroupAccess(ctx, group.Name, r.kind, memberID); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError(fmt.Sprintf("Taking the %s away from the group failed", r.label), err.Error())
	}
}

// ImportState accepts `<group_id>/<member_id>`.
func (r *groupAccessResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	groupID, memberID, ok := strings.Cut(req.ID, "/")
	if !ok || !uuidPattern.MatchString(groupID) || !uuidPattern.MatchString(memberID) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected <group_id>/<%s>, got %q.", r.memberAttr, req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), groupID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(r.memberAttr), memberID)...)
}
