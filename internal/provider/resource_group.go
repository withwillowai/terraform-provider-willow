package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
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

func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Willow group and the MCP servers and toolkits its members can use. " +
			"User membership is not managed here: it usually comes from SCIM or the identity provider. " +
			"For a group SCIM provisions, don't declare it here: look it up with the willow_group data source " +
			"and grant access with willow_group_mcp_server and willow_group_toolkit. " +
			"An attribute left out is not managed: the group keeps its current value.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{Required: true, Description: "Unique group name."},
			"mcp_server_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Description: "IDs of the MCP servers the group can use. Authoritative: servers added in the dashboard are removed; " +
					"set [] to remove them all. Leave unset to manage access elsewhere, for example with willow_group_mcp_server: " +
					"setting both on one group makes each apply undo the other. " +
					"Do not combine with auto_assign_mcps = true." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"toolkit_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Description: "IDs of the toolkits the group can use. Authoritative, like mcp_server_ids; " +
					"don't combine with willow_group_toolkit on the same group." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"auto_assign_users":         keptBool("Add every new user to the group."),
			"auto_assign_machine_users": keptBool("Add every new machine user to the group."),
			"auto_assign_mcps":          keptBool("Give the group every new MCP server."),
			"show_draft_mcps":           keptBool("Show draft MCP servers to the group."),
			"auto_assign_toolkits":      keptBool("Give the group every new toolkit."),
			"show_draft_toolkits":       keptBool("Show draft toolkits to the group."),
			"auto_assign_skills":        keptBool("Give the group every new skill."),
			"show_draft_skills":         keptBool("Show draft skills to the group."),
			"auto_assign_plugins":       keptBool("Give the group every new plugin."),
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

// toInput returns the write for m: with a prior state, only what changed.
func (r *groupResource) toInput(ctx context.Context, m groupModel, prior *groupModel) (client.GroupInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	was := groupModel{}
	if prior != nil {
		was = *prior
	}
	send := func(plan, state attr.Value) bool { return isKnown(plan) && (prior == nil || !plan.Equal(state)) }
	setting := func(plan, state types.Bool) *bool {
		if !send(plan, state) {
			return nil
		}
		return boolPtr(plan)
	}
	settings := client.GroupSettings{
		AutoAssignUsers:        setting(m.AutoAssignUsers, was.AutoAssignUsers),
		AutoAssignMachineUsers: setting(m.AutoAssignMachineUsers, was.AutoAssignMachineUsers),
		AutoAssignMcps:         setting(m.AutoAssignMcps, was.AutoAssignMcps),
		ShowDraftMcps:          setting(m.ShowDraftMcps, was.ShowDraftMcps),
		AutoAssignToolkits:     setting(m.AutoAssignToolkits, was.AutoAssignToolkits),
		ShowDraftToolkits:      setting(m.ShowDraftToolkits, was.ShowDraftToolkits),
		AutoAssignSkills:       setting(m.AutoAssignSkills, was.AutoAssignSkills),
		ShowDraftSkills:        setting(m.ShowDraftSkills, was.ShowDraftSkills),
		AutoAssignPlugins:      setting(m.AutoAssignPlugins, was.AutoAssignPlugins),
	}
	in := client.GroupInput{Name: m.Name.ValueString()}
	if settings != (client.GroupSettings{}) {
		in.Settings = &settings
	}
	if send(m.McpServerIDs, was.McpServerIDs) {
		ids, d := stringsOfSet(ctx, m.McpServerIDs)
		diags.Append(d...)
		in.McpServerIDs = ids
	}
	if send(m.ToolkitIDs, was.ToolkitIDs) {
		ids, d := stringsOfSet(ctx, m.ToolkitIDs)
		diags.Append(d...)
		in.ToolkitIDs = ids
	}
	return in, diags
}

func (r *groupResource) apply(ctx context.Context, g *client.Group, m *groupModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(g.ID)
	m.Name = types.StringValue(g.Name)
	v, d := setOfStrings(ctx, g.IntegrationIDs)
	diags.Append(d...)
	m.McpServerIDs = v
	v, d = setOfStrings(ctx, g.ToolkitIDs)
	diags.Append(d...)
	m.ToolkitIDs = v
	readBool := func(remote *bool) types.Bool { return types.BoolValue(remote != nil && *remote) }
	s := g.Settings
	m.AutoAssignUsers = readBool(s.AutoAssignUsers)
	m.AutoAssignMachineUsers = readBool(s.AutoAssignMachineUsers)
	m.AutoAssignMcps = readBool(s.AutoAssignMcps)
	m.ShowDraftMcps = readBool(s.ShowDraftMcps)
	m.AutoAssignToolkits = readBool(s.AutoAssignToolkits)
	m.ShowDraftToolkits = readBool(s.ShowDraftToolkits)
	m.AutoAssignSkills = readBool(s.AutoAssignSkills)
	m.ShowDraftSkills = readBool(s.ShowDraftSkills)
	m.AutoAssignPlugins = readBool(s.AutoAssignPlugins)
	return diags
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, diags := r.toInput(ctx, plan, nil)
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
	planned := plan
	resp.Diagnostics.Append(r.apply(ctx, group, &plan)...)
	keepPlannedLists(&plan, planned)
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
	in, diags := r.toInput(ctx, plan, &state)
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
	planned := plan
	resp.Diagnostics.Append(r.apply(ctx, group, &plan)...)
	keepUnsentGroup(&plan, planned, state)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// keepPlannedLists gives each known list its planned value. Willow may have
// changed it during the write, such as an MCP server created in the same
// apply joining a group with auto_assign_mcps; the next refresh reads that,
// and a list the config sets then plans it away.
func keepPlannedLists(m *groupModel, planned groupModel) {
	for _, f := range []struct{ dst, p *types.Set }{
		{&m.McpServerIDs, &planned.McpServerIDs},
		{&m.ToolkitIDs, &planned.ToolkitIDs},
	} {
		if isKnown(*f.p) {
			*f.dst = *f.p
		}
	}
}

// keepUnsentGroup keeps the planned lists, and gives each setting the update
// didn't send its planned value.
func keepUnsentGroup(m *groupModel, planned, prior groupModel) {
	keepPlannedLists(m, planned)
	keepBool := func(dst *types.Bool, p, s types.Bool) {
		if isKnown(p) && p.Equal(s) {
			*dst = p
		}
	}
	for _, f := range []struct{ dst, p, s *types.Bool }{
		{&m.AutoAssignUsers, &planned.AutoAssignUsers, &prior.AutoAssignUsers},
		{&m.AutoAssignMachineUsers, &planned.AutoAssignMachineUsers, &prior.AutoAssignMachineUsers},
		{&m.AutoAssignMcps, &planned.AutoAssignMcps, &prior.AutoAssignMcps},
		{&m.ShowDraftMcps, &planned.ShowDraftMcps, &prior.ShowDraftMcps},
		{&m.AutoAssignToolkits, &planned.AutoAssignToolkits, &prior.AutoAssignToolkits},
		{&m.ShowDraftToolkits, &planned.ShowDraftToolkits, &prior.ShowDraftToolkits},
		{&m.AutoAssignSkills, &planned.AutoAssignSkills, &prior.AutoAssignSkills},
		{&m.ShowDraftSkills, &planned.ShowDraftSkills, &prior.ShowDraftSkills},
		{&m.AutoAssignPlugins, &planned.AutoAssignPlugins, &prior.AutoAssignPlugins},
	} {
		keepBool(f.dst, *f.p, *f.s)
	}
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
	var m groupModel
	resp.Diagnostics.Append(r.apply(ctx, group, &m)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
