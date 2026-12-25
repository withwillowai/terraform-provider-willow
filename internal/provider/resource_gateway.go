package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	_ resource.ResourceWithModifyPlan     = &gatewayResource{}
)

// defaultClaims records, per provider instance, which gateway in the plan
// sets default = true. Each resource can only see its own configuration, and
// two claims would move the default back and forth on every apply.
var defaultClaims sync.Map // *client.Client -> *gatewayClaims

type gatewayClaims struct {
	mu    sync.Mutex
	owner string
}

// claimDefault reports the gateway that already claimed the default, if it
// isn't key.
func claimDefault(c *client.Client, key string) string {
	v, _ := defaultClaims.LoadOrStore(c, &gatewayClaims{})
	claims := v.(*gatewayClaims)
	claims.mu.Lock()
	defer claims.mu.Unlock()
	if claims.owner == "" {
		claims.owner = key
	}
	if claims.owner != key {
		return claims.owner
	}
	return ""
}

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
					sameGatewayURL{},
					stringplanmodifier.RequiresReplaceIf(
						func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = !req.ConfigValue.IsNull()
						},
						"Changing a configured url creates a new gateway.", "Changing a configured url creates a new gateway.",
					),
				},
				Description: "URL of the run service you host, such as https://mcp.example.com. For a tunnel, the URL Willow hosts. " +
					"Changing it replaces the gateway. The plan stops when the gateway is the organization default and default = true " +
					"isn't set, or when a willow_mcp_server names it in gateway_id. The new gateway doesn't keep the old one's " +
					"encryption key settings: set them again in Admin Settings > Gateways before saving credentials.",
			},
			"isolated": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				PlanModifiers: replaceBool,
				Description:   "The url only resolves inside your network, so Willow never calls it. Admin-time features that call the gateway (tool listing, guard testing) are unavailable.",
			},
			"label": keptString("Name shown in Admin Settings > Gateways; set \"\" to clear it."),
			"default": schema.BoolAttribute{
				Optional: true,
				Description: "Make this the organization's default run gateway. There is always exactly one default, " +
					"so to move it set default = true on another gateway rather than false here.",
			},
			"auth_secret": schema.StringAttribute{
				Computed: true, Sensitive: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description: "Secret your run service authenticates with (AUTH_SECRET in its webrix-secrets Kubernetes secret). " +
					"Willow returns it only on create, so it is null after terraform import. For a new one, use Rotate Secret in Admin Settings > Gateways: it keeps the gateway, " +
					"but Terraform doesn't see the new secret and keeps the old value here, so set it on your run service yourself. " +
					"terraform apply -replace also issues one, by replacing the gateway: set default = true first if it is the " +
					"organization default (for a tunnel the plan can't check this), and the plan stops if a willow_mcp_server names it in gateway_id.",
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
	m.Label = keepTrimmed(m.Label, g.Label)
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
	if isKnown(plan.Label) && !plan.Label.Equal(state.Label) {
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
	gw, err := r.client.GetGateway(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Importing gateway failed", err.Error())
		return
	}
	if gw.Type == willowHostedGateway {
		resp.Diagnostics.AddError("Willow hosts this gateway",
			"willow_gateway manages gateways you run: a URL or a Willow Tunnel. Willow's own gateway can't be created or deleted, so leave it out of Terraform.")
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

const willowHostedGateway = "withwillow"

// ModifyPlan refuses a second gateway with default = true in the same plan,
// and a replace that would silently move the organization default.
func (r *gatewayResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.client == nil {
		return
	}
	var config, plan gatewayModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !req.State.Raw.IsNull() && !config.Default.ValueBool() {
		var state gatewayModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		// The attributes whose change replaces the gateway; the framework
		// doesn't pass their RequiresReplace on to ModifyPlan.
		replaced := (!config.URL.IsNull() && !plan.URL.Equal(state.URL)) ||
			!plan.Tunnel.Equal(state.Tunnel) || !plan.Isolated.Equal(state.Isolated)
		if replaced && !resp.Diagnostics.HasError() {
			resp.Diagnostics.Append(r.planReplacedDefault(ctx, state.ID.ValueString())...)
		}
	}
	if req.State.Raw.IsNull() && !config.Default.ValueBool() && isKnown(config.URL) {
		resp.Diagnostics.Append(r.planRecreatedDefault(ctx, config.URL.ValueString())...)
	}
	if !config.Default.ValueBool() {
		return
	}
	// Keyed by the configuration, not the ID: a replace plans the gateway twice,
	// once with its ID and once as a new gateway, and both are the same claim.
	key := fmt.Sprintf("gateway url=%q label=%q tunnel=%v isolated=%v",
		config.URL.ValueString(), config.Label.ValueString(), config.Tunnel.ValueBool(), config.Isolated.ValueBool())
	if other := claimDefault(r.client, key); other != "" {
		resp.Diagnostics.AddAttributeError(path.Root("default"), "Two default gateways",
			fmt.Sprintf("Another willow_gateway (%s) also sets default = true. An organization has one default run gateway; "+
				"set it on one gateway only, or each apply moves it back and forth.", other))
	}
}

// planReplacedDefault refuses to replace the organization's default gateway
// unless the config keeps it the default: deleting it moves the default to
// another gateway, often the Willow-hosted one, and the new gateway wouldn't
// take it back.
func (r *gatewayResource) planReplacedDefault(ctx context.Context, id string) diag.Diagnostics {
	var diags diag.Diagnostics
	g, err := r.client.GetGateway(ctx, id)
	if client.IsNotFound(err) {
		return diags
	}
	if err != nil {
		diags.AddError("Reading gateway failed", err.Error())
		return diags
	}
	if g.IsDefaultRun {
		diags.AddAttributeError(path.Root("url"), "Replacing the default gateway",
			"This change replaces the gateway, and it is the organization's default run gateway. Deleting it moves "+
				"the default to another gateway, so servers and agents that don't name a gateway would run elsewhere. "+
				"Set default = true to make the new gateway the default. When the url changes, also set "+
				"lifecycle { create_before_destroy = true }, or they run elsewhere until the new gateway is created. "+
				"The new gateway doesn't keep this one's encryption key settings: set them again in Admin Settings > "+
				"Gateways before saving credentials.")
	}
	return diags
}

// planRecreatedDefault refuses the create half of a replace that Terraform
// decided on itself (-replace, taint), which it plans without the prior state.
// The gateway being replaced is found by its url, which Willow keeps unique.
// A tunnel has no url in the config, so it can't be recognized here.
func (r *gatewayResource) planRecreatedDefault(ctx context.Context, url string) diag.Diagnostics {
	var diags diag.Diagnostics
	gateways, err := r.client.ListGateways(ctx)
	if err != nil {
		diags.AddError("Reading gateways failed", err.Error())
		return diags
	}
	for _, g := range gateways {
		if g.IsDefaultRun && g.Value != nil && normalizeGatewayURL(*g.Value) == normalizeGatewayURL(url) {
			diags.AddAttributeError(path.Root("url"), "Replacing the default gateway",
				"The organization's default run gateway already has this url. Replacing it moves the default to another "+
					"gateway, so servers and agents that don't name a gateway would run elsewhere. For a new auth_secret, "+
					"use Rotate Secret in Admin Settings > Gateways, which keeps the gateway. To replace it anyway, set "+
					"default = true; they run elsewhere until the new gateway is created, and it doesn't keep this one's "+
					"encryption key settings. If the gateway isn't in this Terraform state, import it instead.")
		}
	}
	return diags
}

// sameGatewayURL plans no change for a url that differs from the stored one
// only in what Willow strips (surrounding spaces, trailing slashes).
type sameGatewayURL struct{}

func (sameGatewayURL) Description(context.Context) string {
	return "A url Willow stores the same way is unchanged."
}

func (m sameGatewayURL) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (sameGatewayURL) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !isKnown(req.ConfigValue) || !isKnown(req.StateValue) {
		return
	}
	if normalizeGatewayURL(req.ConfigValue.ValueString()) == normalizeGatewayURL(req.StateValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}
