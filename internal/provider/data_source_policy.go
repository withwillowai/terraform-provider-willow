package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var _ datasource.DataSourceWithConfigure = &policyDataSource{}

// policyDataSource finds one policy made on the Policies page. Policies have
// no name, so it matches on what they are for.
type policyDataSource struct{ client *client.Client }

type policyDataModel struct {
	Type         types.String `tfsdk:"type"`
	AudienceName types.String `tfsdk:"audience_name"`
	TargetKind   types.String `tfsdk:"target_kind"`
	Action       types.String `tfsdk:"action"`
	ID           types.String `tfsdk:"id"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	GroupIDs     types.Set    `tfsdk:"group_ids"`
	UserIDs      types.Set    `tfsdk:"user_ids"`
}

func NewPolicyDataSource() datasource.DataSource { return &policyDataSource{} }

func (d *policyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_policy"
}

func (d *policyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Look up one MCP server, skill or plugin policy from the Policies page. " +
			"Policies have no name, so give enough of type, audience_name, target_kind and action for exactly one to match.",
		Attributes: map[string]schema.Attribute{
			"type": schema.StringAttribute{
				Required:    true,
				Description: "`capability.mcp_server`, `capability.skill` or `capability.plugin`.",
				Validators: []validator.String{stringvalidator.OneOf(
					"capability.mcp_server", "capability.skill", "capability.plugin")},
			},
			"audience_name": schema.StringAttribute{
				Optional:    true,
				Description: "Title of the policy's audience, as shown on the Policies page.",
			},
			"target_kind": schema.StringAttribute{
				Optional:    true,
				Description: "Kind of one of the policy's targets: `unmanaged` for every unmanaged one, `any`, `integration` or `capability_hash`.",
			},
			"action": schema.StringAttribute{
				Optional:    true,
				Description: "The policy's action, such as `block` or `warn`.",
			},
			"id":        schema.StringAttribute{Computed: true},
			"enabled":   schema.BoolAttribute{Computed: true},
			"group_ids": schema.SetAttribute{ElementType: types.StringType, Computed: true},
			"user_ids":  schema.SetAttribute{ElementType: types.StringType, Computed: true},
		},
	}
}

func (d *policyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromDataSource(req, resp)
}

func policyMatches(p client.Policy, m policyDataModel) bool {
	if !m.AudienceName.IsNull() && p.Audience.Name != m.AudienceName.ValueString() {
		return false
	}
	if !m.Action.IsNull() && p.Value.Action != m.Action.ValueString() {
		return false
	}
	if !m.TargetKind.IsNull() {
		for _, t := range p.Targets {
			if t.Kind == m.TargetKind.ValueString() {
				return true
			}
		}
		return false
	}
	return true
}

func describePolicy(p client.Policy) string {
	kinds := make([]string, 0, len(p.Targets))
	for _, t := range p.Targets {
		kinds = append(kinds, t.Kind)
	}
	return fmt.Sprintf("%s (audience %q, targets %s, action %s)",
		p.ID, p.Audience.Name, strings.Join(kinds, ","), p.Value.Action)
}

func (d *policyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m policyDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	policies, err := d.client.ListPolicies(ctx, m.Type.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading policies failed", err.Error())
		return
	}
	var matches []client.Policy
	for _, p := range policies {
		if policyMatches(p, m) {
			matches = append(matches, p)
		}
	}
	if len(matches) != 1 {
		found := make([]string, 0, len(policies))
		for _, p := range policies {
			found = append(found, "\n  "+describePolicy(p))
		}
		resp.Diagnostics.AddError(
			fmt.Sprintf("Expected exactly one matching policy, found %d", len(matches)),
			fmt.Sprintf("Narrow it down with audience_name, target_kind or action. Policies of type %s:%s",
				m.Type.ValueString(), strings.Join(found, "")))
		return
	}
	p := matches[0]
	m.ID = types.StringValue(p.ID)
	m.Enabled = types.BoolValue(p.Enabled)
	groups, diags := setOfStrings(ctx, p.Audience.Include.Groups)
	resp.Diagnostics.Append(diags...)
	users, diags := setOfStrings(ctx, p.Audience.Include.Users)
	resp.Diagnostics.Append(diags...)
	m.GroupIDs = groups
	m.UserIDs = users
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
