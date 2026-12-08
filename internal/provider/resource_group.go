package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                = &groupResource{}
	_ resource.ResourceWithConfigure   = &groupResource{}
	_ resource.ResourceWithImportState = &groupResource{}
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func NewGroupResource() resource.Resource { return &groupResource{} }

type groupResource struct{ client *client.Client }

type groupModel struct {
	ID                     types.String `tfsdk:"id"`
	Name                   types.String `tfsdk:"name"`
	McpServerIDs           types.Set    `tfsdk:"mcp_server_ids"`
	ToolkitIDs             types.Set    `tfsdk:"toolkit_ids"`
	AutoAssignUsers        types.Bool   `tfsdk:"auto_assign_users"`
	AutoAssignMachineUsers types.Bool   `tfsdk:"auto_assign_machine_users"`
	AutoAssignMcps         types.Bool   `tfsdk:"auto_assign_mcps"`
	ShowDraftMcps          types.Bool   `tfsdk:"show_draft_mcps"`
	AutoAssignToolkits     types.Bool   `tfsdk:"auto_assign_toolkits"`
	ShowDraftToolkits      types.Bool   `tfsdk:"show_draft_toolkits"`
	AutoAssignSkills       types.Bool   `tfsdk:"auto_assign_skills"`
	ShowDraftSkills        types.Bool   `tfsdk:"show_draft_skills"`
	AutoAssignPlugins      types.Bool   `tfsdk:"auto_assign_plugins"`
}

func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func optionalBool(description string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional:    true,
		Description: description + " Left unmanaged when not set.",
	}
}

func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Willow group and the MCP servers and toolkits its members can use. " +
			"User membership is not managed here: it usually comes from SCIM or the identity provider. " +
			"For a group SCIM provisions, don't declare it here: look it up with the willow_group data source " +
			"and grant access with willow_group_mcp_server and willow_group_toolkit.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{Required: true, Description: "Unique group name."},
			"mcp_server_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "IDs of the MCP servers the group can use. Authoritative: servers added in the dashboard are removed. " +
					"Leave unset to manage access elsewhere, for example with willow_group_mcp_server. " +
					"Do not combine with auto_assign_mcps = true.",
			},
			"toolkit_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "IDs of the toolkits the group can use. Authoritative, like mcp_server_ids.",
			},
			"auto_assign_users":         optionalBool("Add every new user to the group."),
			"auto_assign_machine_users": optionalBool("Add every new machine user to the group."),
			"auto_assign_mcps":          optionalBool("Give the group every new MCP server."),
			"show_draft_mcps":           optionalBool("Show draft MCP servers to the group."),
			"auto_assign_toolkits":      optionalBool("Give the group every new toolkit."),
			"show_draft_toolkits":       optionalBool("Show draft toolkits to the group."),
			"auto_assign_skills":        optionalBool("Give the group every new skill."),
			"show_draft_skills":         optionalBool("Show draft skills to the group."),
			"auto_assign_plugins":       optionalBool("Give the group every new plugin."),
		},
	}
}

func (r *groupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func boolPtr(v types.Bool) *bool {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	b := v.ValueBool()
	return &b
}

func (r *groupResource) toInput(ctx context.Context, m groupModel) (client.GroupInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	settings := &client.GroupSettings{
		AutoAssignUsers:        boolPtr(m.AutoAssignUsers),
		AutoAssignMachineUsers: boolPtr(m.AutoAssignMachineUsers),
		AutoAssignMcps:         boolPtr(m.AutoAssignMcps),
		ShowDraftMcps:          boolPtr(m.ShowDraftMcps),
		AutoAssignToolkits:     boolPtr(m.AutoAssignToolkits),
		ShowDraftToolkits:      boolPtr(m.ShowDraftToolkits),
		AutoAssignSkills:       boolPtr(m.AutoAssignSkills),
		ShowDraftSkills:        boolPtr(m.ShowDraftSkills),
		AutoAssignPlugins:      boolPtr(m.AutoAssignPlugins),
	}
	servers, d := stringsOfSet(ctx, m.McpServerIDs)
	diags.Append(d...)
	toolkits, d := stringsOfSet(ctx, m.ToolkitIDs)
	diags.Append(d...)
	return client.GroupInput{
		Name:         m.Name.ValueString(),
		Settings:     settings,
		McpServerIDs: servers,
		ToolkitIDs:   toolkits,
	}, diags
}

// apply reads managed attributes only: unset ones stay null.
func (r *groupResource) apply(ctx context.Context, g *client.Group, m *groupModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(g.ID)
	m.Name = types.StringValue(g.Name)
	if !m.McpServerIDs.IsNull() {
		v, d := setOfStrings(ctx, g.IntegrationIDs)
		diags.Append(d...)
		m.McpServerIDs = v
	}
	if !m.ToolkitIDs.IsNull() {
		v, d := setOfStrings(ctx, g.ToolkitIDs)
		diags.Append(d...)
		m.ToolkitIDs = v
	}
	readBool := func(current types.Bool, remote *bool) types.Bool {
		if current.IsNull() {
			return current
		}
		return types.BoolValue(remote != nil && *remote)
	}
	s := g.Settings
	m.AutoAssignUsers = readBool(m.AutoAssignUsers, s.AutoAssignUsers)
	m.AutoAssignMachineUsers = readBool(m.AutoAssignMachineUsers, s.AutoAssignMachineUsers)
	m.AutoAssignMcps = readBool(m.AutoAssignMcps, s.AutoAssignMcps)
	m.ShowDraftMcps = readBool(m.ShowDraftMcps, s.ShowDraftMcps)
	m.AutoAssignToolkits = readBool(m.AutoAssignToolkits, s.AutoAssignToolkits)
	m.ShowDraftToolkits = readBool(m.ShowDraftToolkits, s.ShowDraftToolkits)
	m.AutoAssignSkills = readBool(m.AutoAssignSkills, s.AutoAssignSkills)
	m.ShowDraftSkills = readBool(m.ShowDraftSkills, s.ShowDraftSkills)
	m.AutoAssignPlugins = readBool(m.AutoAssignPlugins, s.AutoAssignPlugins)
	return diags
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, diags := r.toInput(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateGroup(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating group failed", err.Error())
		return
	}
	group, err := r.client.GetGroup(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError("Reading created group failed", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, group, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.client.GetGroup(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading group failed", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, group, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, diags := r.toInput(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The API addresses groups by name; look up the live one in case it was
	// renamed outside Terraform.
	current, err := r.client.GetGroup(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading group before update failed", err.Error())
		return
	}
	if err := r.client.UpdateGroup(ctx, current.Name, in); err != nil {
		resp.Diagnostics.AddError("Updating group failed", err.Error())
		return
	}
	group, err := r.client.GetGroup(ctx, current.ID)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated group failed", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, group, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetGroup(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading group before delete failed", err.Error())
		return
	}
	if err := r.client.DeleteGroup(ctx, current.Name); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting group failed", err.Error())
	}
}

// ImportState accepts a group ID or name.
func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var group *client.Group
	var err error
	if uuidPattern.MatchString(req.ID) {
		group, err = r.client.GetGroup(ctx, req.ID)
	} else {
		group, err = r.client.GetGroupByName(ctx, req.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Importing group failed", err.Error())
		return
	}
	// Non-null values mark attributes for Read to fill in, so the first plan
	// after import shows the group as it is.
	m := groupModel{
		ID:           types.StringValue(group.ID),
		Name:         types.StringValue(group.Name),
		McpServerIDs: types.SetValueMust(types.StringType, nil),
		ToolkitIDs:   types.SetValueMust(types.StringType, nil),
	}
	marker := func(remote *bool) types.Bool {
		if remote == nil {
			return types.BoolNull()
		}
		return types.BoolValue(*remote)
	}
	s := group.Settings
	m.AutoAssignUsers = marker(s.AutoAssignUsers)
	m.AutoAssignMachineUsers = marker(s.AutoAssignMachineUsers)
	m.AutoAssignMcps = marker(s.AutoAssignMcps)
	m.ShowDraftMcps = marker(s.ShowDraftMcps)
	m.AutoAssignToolkits = marker(s.AutoAssignToolkits)
	m.ShowDraftToolkits = marker(s.ShowDraftToolkits)
	m.AutoAssignSkills = marker(s.AutoAssignSkills)
	m.ShowDraftSkills = marker(s.ShowDraftSkills)
	m.AutoAssignPlugins = marker(s.AutoAssignPlugins)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
