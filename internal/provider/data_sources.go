package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ datasource.DataSourceWithConfigure = &mcpServerDataSource{}
	_ datasource.DataSourceWithConfigure = &groupDataSource{}
)

// mcpServerDataSource looks up a server managed elsewhere (dashboard, Git sync)
// so Terraform-managed groups and toolkits can reference it.
type mcpServerDataSource struct{ client *client.Client }

type mcpServerDataModel struct {
	Slug      types.String `tfsdk:"slug"`
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Status    types.String `tfsdk:"status"`
	ManagedBy types.String `tfsdk:"managed_by"`
}

func NewMcpServerDataSource() datasource.DataSource { return &mcpServerDataSource{} }

func (d *mcpServerDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mcp_server"
}

func (d *mcpServerDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Look up an existing org-level MCP server by slug.",
		Attributes: map[string]schema.Attribute{
			"slug":       schema.StringAttribute{Required: true},
			"id":         schema.StringAttribute{Computed: true},
			"name":       schema.StringAttribute{Computed: true},
			"status":     schema.StringAttribute{Computed: true},
			"managed_by": schema.StringAttribute{Computed: true, Description: "\"terraform\" when a Terraform configuration owns it."},
		},
	}
}

func (d *mcpServerDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSource(req, resp)
}

func (d *mcpServerDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m mcpServerDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, err := d.client.GetMcpServer(ctx, m.Slug.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading MCP server failed", err.Error())
		return
	}
	m.ID = types.StringValue(s.ID)
	m.Name = types.StringValue(s.Name)
	m.Status = types.StringValue(s.Status)
	m.ManagedBy = stringOrNull(s.ManagedBy)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

type groupDataSource struct{ client *client.Client }

type groupDataModel struct {
	Name         types.String `tfsdk:"name"`
	ID           types.String `tfsdk:"id"`
	McpServerIDs types.Set    `tfsdk:"mcp_server_ids"`
	ToolkitIDs   types.Set    `tfsdk:"toolkit_ids"`
	ManagedBy    types.String `tfsdk:"managed_by"`
}

func NewGroupDataSource() datasource.DataSource { return &groupDataSource{} }

func (d *groupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (d *groupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Look up an existing group by name, such as one provisioned through SCIM.",
		Attributes: map[string]schema.Attribute{
			"name":           schema.StringAttribute{Required: true},
			"id":             schema.StringAttribute{Computed: true},
			"mcp_server_ids": schema.SetAttribute{ElementType: types.StringType, Computed: true},
			"toolkit_ids":    schema.SetAttribute{ElementType: types.StringType, Computed: true},
			"managed_by":     schema.StringAttribute{Computed: true},
		},
	}
}

func (d *groupDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSource(req, resp)
}

func (d *groupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m groupDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	g, err := d.client.GetGroupByName(ctx, m.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading group failed", err.Error())
		return
	}
	m.ID = types.StringValue(g.ID)
	servers, diags := setOfStrings(ctx, g.IntegrationIDs)
	resp.Diagnostics.Append(diags...)
	toolkits, diags := setOfStrings(ctx, g.ToolkitIDs)
	resp.Diagnostics.Append(diags...)
	m.McpServerIDs = servers
	m.ToolkitIDs = toolkits
	m.ManagedBy = stringOrNull(g.ManagedBy)
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
