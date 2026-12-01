package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                   = &gatewayResource{}
	_ resource.ResourceWithConfigure      = &gatewayResource{}
	_ resource.ResourceWithImportState    = &gatewayResource{}
	_ resource.ResourceWithValidateConfig = &gatewayResource{}
)

func NewGatewayResource() resource.Resource { return &gatewayResource{} }

type gatewayResource struct{ client *client.Client }

type gatewayModel struct {
	ID         types.String `tfsdk:"id"`
	Tunnel     types.Bool   `tfsdk:"tunnel"`
	URL        types.String `tfsdk:"url"`
	Isolated   types.Bool   `tfsdk:"isolated"`
	Label      types.String `tfsdk:"label"`
	Default    types.Bool   `tfsdk:"default"`
	AuthSecret types.String `tfsdk:"auth_secret"`
}

func (r *gatewayResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gateway"
}

func (r *gatewayResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replaceBool := []planmodifier.Bool{boolplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A run gateway for a hybrid deployment: either a Willow Tunnel that your run service dials out to " +
			"(no inbound access needed), or the URL of a run service you host. The API token needs the gateway:write scope.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"tunnel": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				PlanModifiers: replaceBool,
				Description:   "Create a Willow Tunnel. Willow hosts the URL and your run service connects out to it with auth_secret. Conflicts with url.",
			},
			"url": schema.StringAttribute{
				Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIf(
						func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = !req.ConfigValue.IsNull()
						},
						"Changing a configured url creates a new gateway.", "Changing a configured url creates a new gateway.",
					),
				},
				Description: "URL of the run service you host, such as https://mcp.example.com. For a tunnel, the URL Willow hosts.",
			},
			"isolated": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				PlanModifiers: replaceBool,
				Description:   "The url only resolves inside your network, so Willow never calls it. Admin-time features that call the gateway (tool listing, guard testing) are unavailable.",
			},
			"label": schema.StringAttribute{
				Optional:    true,
				Description: "Name shown in Admin Settings > Gateways.",
			},
			"default": schema.BoolAttribute{
				Optional: true,
				Description: "Make this the organization's default run gateway. There is always exactly one default, " +
					"so to move it set default = true on another gateway rather than false here.",
			},
			"auth_secret": schema.StringAttribute{
				Computed: true, Sensitive: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description: "Secret your run service authenticates with (AUTH_SECRET in its webrix-secrets Kubernetes secret). " +
					"Willow returns it only on create, so it is null after terraform import; use terraform apply -replace to issue a new one.",
			},
		},
	}
}

func (r *gatewayResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m gatewayModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.Tunnel.IsUnknown() || m.URL.IsUnknown() {
		return
	}
	tunnel := m.Tunnel.ValueBool()
	switch {
	case tunnel && !m.URL.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("url"), "Conflicting gateway settings",
			"A tunnel gets its URL from Willow; remove url or set tunnel = false.")
	case !tunnel && m.URL.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("url"), "Missing gateway URL",
			"Set url to your run service, or tunnel = true for a Willow Tunnel.")
	case tunnel && m.Isolated.ValueBool():
		resp.Diagnostics.AddAttributeError(path.Root("isolated"), "Conflicting gateway settings",
			"A tunnel can't be isolated: Willow reaches it through the tunnel.")
	}
}

func (r *gatewayResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *gatewayResource) apply(g *client.Gateway, m *gatewayModel) {
	m.ID = types.StringValue(g.ID)
	m.Tunnel = types.BoolValue(g.Tunnel != nil && *g.Tunnel)
	m.Isolated = types.BoolValue(g.Isolated != nil && *g.Isolated)
	if m.URL.IsNull() || m.URL.IsUnknown() || g.Value == nil || normalizeGatewayURL(m.URL.ValueString()) != *g.Value {
		m.URL = stringOrNull(g.Value)
	}
	if g.Label != nil && *g.Label != "" {
		m.Label = types.StringValue(*g.Label)
	} else {
		m.Label = types.StringNull()
	}
	if !m.Default.IsNull() {
		m.Default = types.BoolValue(g.IsDefaultRun)
	}
}

func (r *gatewayResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan gatewayModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateGateway(ctx, client.GatewayInput{
		URL:        plan.URL.ValueString(),
		Tunnel:     plan.Tunnel.ValueBool(),
		Isolated:   plan.Isolated.ValueBool(),
		SetDefault: plan.Default.ValueBool(),
		Label:      plan.Label.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating gateway failed", err.Error())
		return
	}
	plan.AuthSecret = types.StringValue(created.AuthSecret)
	gw, err := r.client.GetGateway(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError("Reading created gateway failed", err.Error())
		return
	}
	r.apply(gw, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *gatewayResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state gatewayModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	gw, err := r.client.GetGateway(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading gateway failed", err.Error())
		return
	}
	r.apply(gw, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *gatewayResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state gatewayModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	current, err := r.client.GetGateway(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Reading gateway failed", err.Error())
		return
	}
	if plan.Default.ValueBool() && !current.IsDefaultRun {
		if err := r.client.SetDefaultGateway(ctx, id); err != nil {
			resp.Diagnostics.AddError("Setting default gateway failed", err.Error())
			return
		}
	} else if !plan.Default.IsNull() && !plan.Default.ValueBool() && current.IsDefaultRun {
		resp.Diagnostics.AddAttributeError(path.Root("default"), "Can't unset the default gateway",
			"The organization always has one default run gateway. Set default = true on another gateway instead.")
		return
	}
	if !plan.Label.Equal(state.Label) {
		if err := r.client.SetGatewayLabel(ctx, id, stringPtr(plan.Label)); err != nil {
			resp.Diagnostics.AddError("Renaming gateway failed", err.Error())
			return
		}
	}
	gw, err := r.client.GetGateway(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated gateway failed", err.Error())
		return
	}
	r.apply(gw, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *gatewayResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state gatewayModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteGateway(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting gateway failed", err.Error())
	}
}

// normalizeGatewayURL matches how Willow stores a gateway URL.
func normalizeGatewayURL(u string) string {
	return strings.TrimRight(strings.TrimSpace(u), "/")
}

// ImportState takes the gateway ID shown in Admin Settings > Gateways.
func (r *gatewayResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
