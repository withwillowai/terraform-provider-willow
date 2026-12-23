package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                   = &mcpServerResource{}
	_ resource.ResourceWithConfigure      = &mcpServerResource{}
	_ resource.ResourceWithImportState    = &mcpServerResource{}
	_ resource.ResourceWithValidateConfig = &mcpServerResource{}
	_ resource.ResourceWithModifyPlan     = &mcpServerResource{}
)

func NewMcpServerResource() resource.Resource { return &mcpServerResource{} }

type mcpServerResource struct{ client *client.Client }

// republishTimeout bounds publishing a server again after a failed delete,
// which an interrupt doesn't cancel.
const republishTimeout = 15 * time.Second

// takeBackTimeout bounds removing a new server whose create failed halfway,
// which an interrupt doesn't cancel.
const takeBackTimeout = 15 * time.Second

type mcpServerAuthModel struct {
	Type          types.String         `tfsdk:"type"`
	ClientID      types.String         `tfsdk:"client_id"`
	AuthURL       types.String         `tfsdk:"auth_url"`
	TokenURL      types.String         `tfsdk:"token_url"`
	HowtoMarkdown types.String         `tfsdk:"howto_markdown"`
	Scopes        types.List           `tfsdk:"scopes"`
	Client        jsontypes.Normalized `tfsdk:"client"`
	APIKey        types.String         `tfsdk:"api_key"`
	APIKeyReset   types.String         `tfsdk:"api_key_reset_deadline"`
}

var mcpServerAuthTypes = map[string]attr.Type{
	"type":                   types.StringType,
	"client_id":              types.StringType,
	"auth_url":               types.StringType,
	"token_url":              types.StringType,
	"howto_markdown":         types.StringType,
	"scopes":                 types.ListType{ElemType: types.StringType},
	"client":                 jsontypes.NormalizedType{},
	"api_key":                types.StringType,
	"api_key_reset_deadline": types.StringType,
}

// The auth attributes Willow returns, which a configuration may leave out.
var mcpServerAuthComputed = []string{"client_id", "auth_url", "token_url", "howto_markdown", "scopes", "api_key_reset_deadline"}

type mcpServerModel struct {
	ID               types.String         `tfsdk:"id"`
	Slug             types.String         `tfsdk:"slug"`
	Name             types.String         `tfsdk:"name"`
	Description      types.String         `tfsdk:"description"`
	LogoURL          types.String         `tfsdk:"logo_url"`
	Status           types.String         `tfsdk:"status"`
	Connector        types.String         `tfsdk:"connector"`
	Config           jsontypes.Normalized `tfsdk:"config"`
	Auth             types.Object         `tfsdk:"auth"`
	Headers          types.Map            `tfsdk:"headers"`
	BaseURL          types.String         `tfsdk:"base_url"`
	Settings         types.Map            `tfsdk:"settings"`
	TimeoutMs        types.Int64          `tfsdk:"timeout_ms"`
	MaxResponseChars types.Int64          `tfsdk:"max_response_chars"`
	DisableTools     types.Bool           `tfsdk:"disable_tools"`
	DisableResources types.Bool           `tfsdk:"disable_resources"`
	DisablePrompts   types.Bool           `tfsdk:"disable_prompts"`
	AutoSyncTools    types.Bool           `tfsdk:"auto_sync_tools"`
	LocalMcp         types.Bool           `tfsdk:"local_mcp"`
	Metadata         jsontypes.Normalized `tfsdk:"metadata"`
	GatewayID        types.String         `tfsdk:"gateway_id"`
	OAuthOnGateway   types.Bool           `tfsdk:"oauth_on_gateway"`
	Tools            types.Map            `tfsdk:"tools"`
}

type mcpServerToolModel struct {
	Enabled       types.Bool   `tfsdk:"enabled"`
	ForceApproval types.String `tfsdk:"force_approval"`
}

var mcpServerToolType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"enabled":        types.BoolType,
	"force_approval": types.StringType,
}}

// noApproval is force_approval's value for a tool that explicitly needs none.
const noApproval = "none"

func (r *mcpServerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mcp_server"
}

const keptWhenLeftOut = " Left out, Willow keeps its current value, including one set in the dashboard."

func keptString(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true, Computed: true,
		Description:   description + keptWhenLeftOut,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func keptBool(description string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional: true, Computed: true,
		Description:   description + keptWhenLeftOut,
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
}

func keptInt64(description string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Optional: true, Computed: true,
		Description:   description + keptWhenLeftOut,
		PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
	}
}

func (r *mcpServerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An org-level MCP server: a custom (proxied) server, or a built-in connector server such as kubernetes. " +
			"An attribute left out is not managed: the server keeps its current value, so settings made in the dashboard stay. " +
			"Published servers are unpublished before they are destroyed; one with unpublished dashboard changes isn't " +
			"destroyed until they are published or discarded.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "Server ID. Use it in willow_group.mcp_server_ids and willow_toolkit.tools.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Description:   "Unique slug: lowercase letters, digits and hyphens. Changing it replaces the server.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{slugValidator()},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Display name. Willow trims surrounding whitespace.",
			},
			"description": keptString("Description; set \"\" to clear it. Willow trims surrounding whitespace."),
			"logo_url":    keptString("Logo URL; set \"\" to clear it."),
			"status": schema.StringAttribute{
				Optional: true, Computed: true,
				Description: "active (published to users) or draft. A new server is created as a draft unless this says active; " +
					"a server replaced under the same slug, such as on a gateway move, keeps its status, while a new slug creates a draft." +
					keptWhenLeftOut,
				Validators: []validator.String{stringvalidator.OneOf("active", "draft")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					defaultOnCreate("draft"),
				},
			},
			"connector": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "The server's connector: proxy-mcp for a custom server, or a built-in connector such as kubernetes. " +
					"Set it to create a built-in connector server. Changing it replaces the server.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"config": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Optional:   true,
				Computed:   true,
				Sensitive:  true,
				Description: "Required to create a custom server; leave out for a built-in connector server. " +
					"The MCP server definition as JSON, the same shape as an mcp.json entry " +
					"(for example jsonencode({ url = \"https://...\" }) or jsonencode({ command = \"npx\", args = [...] })). " +
					"It can hold credentials (env values, URL query values, secret arguments), so it is sensitive, " +
					"and an imported server's credentials are kept in state. Prefer {{vault.NAME}} references.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"auth": schema.SingleNestedAttribute{
				Optional: true,
				Computed: true,
				Description: "How users authenticate to the upstream server. Left out, the server keeps the sign-in it has, " +
					"with its secrets; set type = \"none\" to remove it. Required to create a built-in connector server: " +
					"apiKey, or none for a connector without sign-in. Changing the type drops the old type's settings and secrets, " +
					"and users sign in again.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
				Attributes: map[string]schema.Attribute{
					"type": schema.StringAttribute{
						Required:   true,
						Validators: []validator.String{stringvalidator.OneOf("none", "proxy-passthrough", "proxy-api-key", "proxy-oauth", "apiKey")},
						Description: "none, proxy-passthrough, proxy-api-key or proxy-oauth for a custom server; " +
							"apiKey for a built-in connector server that uses one org-shared key.",
					},
					"client_id":      keptString("OAuth client ID (proxy-oauth)."),
					"auth_url":       keptString("OAuth authorization URL (proxy-oauth)."),
					"token_url":      keptString("OAuth token URL (proxy-oauth)."),
					"howto_markdown": keptString("Instructions shown to users (proxy-api-key)."),
					"scopes": schema.ListAttribute{
						ElementType: types.StringType,
						Optional:    true,
						Computed:    true,
						Description: "OAuth scopes requested at sign-in (proxy-oauth); set [] to clear them. " +
							"With no scopes, Willow requests the scopes the server advertises." + keptWhenLeftOut,
						PlanModifiers: []planmodifier.List{listplanmodifier.UseStateForUnknown()},
					},
					"client": schema.StringAttribute{
						CustomType: jsontypes.NormalizedType{},
						Optional:   true,
						Sensitive:  true,
						Description: "OAuth client registration as JSON, such as jsonencode({ client_secret = var.secret }) (proxy-oauth). " +
							"Write-only: Willow never returns it, so changes made outside Terraform are not detected. " +
							"Left out, Willow keeps the stored client and secret.",
					},
					"api_key": schema.StringAttribute{
						Optional:  true,
						Sensitive: true,
						Description: "The org-shared key (apiKey), such as a Kubernetes service-account token. Write-only: Willow never returns it, " +
							"so a key changed in the dashboard is not detected. Left out, Willow keeps the stored key.",
					},
					"api_key_reset_deadline": keptString("Date (ISO 8601) by which the key must be replaced; admins are alerted as it nears (apiKey)."),
				},
			},
			"headers": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Sensitive:   true,
				Description: "Headers sent to the upstream server; set {} to remove them all. Willow never returns header values, " +
					"so a value changed outside Terraform is not detected, and a header added in the dashboard shows as ********. " +
					"After an import, the first apply writes the configured values once." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"base_url": keptString("Base URL of a built-in connector server's upstream API."),
			"settings": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Sensitive:   true,
				Description: "Connector settings. Secret-named values may be returned masked, like secret headers." +
					keptWhenLeftOut,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"timeout_ms":         keptInt64("How long a tool call may go silent, in ms (max 600000)."),
			"max_response_chars": keptInt64("Longest tool response passed on, in characters."),
			"disable_tools":      keptBool("Hide the server's tools (custom server)."),
			"disable_resources":  keptBool("Hide the server's resources (custom server)."),
			"disable_prompts":    keptBool("Hide the server's prompts (custom server)."),
			"auto_sync_tools":    keptBool("Keep the tool list in sync with the upstream server (custom server)."),
			"local_mcp":          keptBool("Run the server on the user's machine (stdio) rather than the gateway (custom server)."),
			"metadata": schema.StringAttribute{
				CustomType:    jsontypes.NormalizedType{},
				Optional:      true,
				Computed:      true,
				Description:   "Free-form metadata as a JSON object; set jsonencode({}) to clear it." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"gateway_id": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "ID of the run gateway the server runs on, such as willow_gateway.prod.id. " +
					"Left out, the server keeps the gateway it has: the organization default for a new server. " +
					"The server's secrets are encrypted for its gateway, so moving it to another gateway replaces the server, " +
					"and users connect again. Setting the gateway a server already runs on, such as the default, changes it in place.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"oauth_on_gateway": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "Handle OAuth on the run gateway: the sign-in, token renewal and token encryption run on " +
					"gateway_id instead of Willow's connect service. Only for a gateway you host. " +
					"Left out, the server keeps its current setting.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"tools": schema.MapNestedAttribute{
				Optional: true,
				Description: "What the organization sets for tools, by tool slug. Terraform owns each attribute it sets, and the dashboard shows it " +
					"read-only; every tool and attribute it leaves out is set in the dashboard. Tool names, descriptions and schemas are " +
					"never set here: they keep following the upstream server or Willow's catalog. Removing a tool from the map hands it " +
					"back to the dashboard with its current value. A tool the server doesn't list yet (such as on a new server) gives a " +
					"warning, and Willow applies its settings when the server first lists it. Left out, Terraform doesn't manage tools.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"enabled": schema.BoolAttribute{
							Optional:    true,
							Description: "Whether users can call the tool.",
						},
						"force_approval": schema.StringAttribute{
							Optional:    true,
							Description: "Approval each call needs: user, admin, or none.",
							Validators:  []validator.String{stringvalidator.OneOf("user", "admin", noApproval)},
						},
					},
				},
			},
		},
	}
}

// toolSettingsInput is the complete tools map of m, as Willow takes it.
func toolSettingsInput(ctx context.Context, m mcpServerModel, diags *diag.Diagnostics) *map[string]client.ToolSetting {
	tools := map[string]mcpServerToolModel{}
	diags.Append(m.Tools.ElementsAs(ctx, &tools, false)...)
	out := make(map[string]client.ToolSetting, len(tools))
	for slug, t := range tools {
		var setting client.ToolSetting
		if isKnown(t.Enabled) {
			v := t.Enabled.ValueBool()
			setting.Enabled = &v
		}
		if isKnown(t.ForceApproval) {
			if t.ForceApproval.ValueString() == noApproval {
				setting.ForceApproval = json.RawMessage("null")
			} else {
				setting.ForceApproval, _ = json.Marshal(t.ForceApproval.ValueString())
			}
		}
		out[slug] = setting
	}
	return &out
}

// toolsState is what Willow says Terraform sets for each tool. An entry of
// prior that sets nothing is kept: Willow has nothing to return for it.
func toolsState(ctx context.Context, settings map[string]client.ToolSetting, prior types.Map, diags *diag.Diagnostics) types.Map {
	tools := make(map[string]mcpServerToolModel, len(settings))
	priorTools := map[string]mcpServerToolModel{}
	diags.Append(prior.ElementsAs(ctx, &priorTools, false)...)
	for slug, t := range priorTools {
		if t.Enabled.IsNull() && t.ForceApproval.IsNull() {
			tools[slug] = t
		}
	}
	for slug, s := range settings {
		t := mcpServerToolModel{Enabled: types.BoolNull(), ForceApproval: types.StringNull()}
		if s.Enabled != nil {
			t.Enabled = types.BoolValue(*s.Enabled)
		}
		if len(s.ForceApproval) > 0 {
			var v *string
			_ = json.Unmarshal(s.ForceApproval, &v)
			if v == nil {
				t.ForceApproval = types.StringValue(noApproval)
			} else {
				t.ForceApproval = types.StringValue(*v)
			}
		}
		tools[slug] = t
	}
	out, d := types.MapValueFrom(ctx, mcpServerToolType, tools)
	diags.Append(d...)
	return out
}

// keepPlannedTools puts the planned tools map back into m after a write, as
// Terraform requires, and warns about the tools Willow didn't apply. The next
// refresh reads those as missing, so the next apply sends them again.
func keepPlannedTools(planned types.Map, m *mcpServerModel, diags *diag.Diagnostics) {
	if !isKnown(planned) {
		return
	}
	applied := m.Tools.Elements()
	var missing []string
	for slug, want := range planned.Elements() {
		if got, ok := applied[slug]; !ok || !got.Equal(want) {
			missing = append(missing, slug)
		}
	}
	m.Tools = planned
	if len(missing) == 0 {
		return
	}
	sort.Strings(missing)
	diags.AddAttributeWarning(path.Root("tools"), "Some tool settings are not applied yet",
		fmt.Sprintf("MCP server %q doesn't list these tools: %s. Check their names. If the server is new, "+
			"Willow applies these settings when it first lists the tools; a self-hosted Willow may need an update to support tools.",
			m.Slug.ValueString(), strings.Join(missing, ", ")))
}

func (r *mcpServerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func isKnown(v attr.Value) bool { return !v.IsNull() && !v.IsUnknown() }

func authOf(ctx context.Context, o types.Object) (*mcpServerAuthModel, diag.Diagnostics) {
	if !isKnown(o) {
		return nil, nil
	}
	var a mcpServerAuthModel
	diags := o.As(ctx, &a, objectAsOptions)
	return &a, diags
}

func authObject(ctx context.Context, a *mcpServerAuthModel) (types.Object, diag.Diagnostics) {
	if a == nil {
		return types.ObjectNull(mcpServerAuthTypes), nil
	}
	return types.ObjectValueFrom(ctx, mcpServerAuthTypes, a)
}

func isBuiltin(connector types.String) bool {
	return isKnown(connector) && connector.ValueString() != client.ProxyConnectorID
}

// toInput returns the write for m. With a prior state it holds only what
// changed, so Willow keeps everything else as it is; a create (prior nil)
// sends every known value.
func (r *mcpServerResource) toInput(ctx context.Context, m mcpServerModel, prior *mcpServerModel) (client.McpServerInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	was := mcpServerModel{}
	if prior != nil {
		was = *prior
	}
	send := func(plan, state attr.Value) bool { return isKnown(plan) && (prior == nil || !plan.Equal(state)) }
	builtin := isBuiltin(m.Connector)

	in := client.McpServerInput{Slug: m.Slug.ValueString()}
	if prior == nil && builtin {
		in.ConnectorID = m.Connector.ValueString()
	}
	if send(m.Name, was.Name) {
		in.Name = stringPtr(m.Name)
	}
	if send(m.Description, was.Description) {
		in.Description = stringPtr(m.Description)
	}
	if send(m.LogoURL, was.LogoURL) {
		in.LogoURL = stringPtr(m.LogoURL)
	}
	if send(m.Status, was.Status) {
		in.Status = m.Status.ValueString()
	}
	if send(m.Config, was.Config) {
		in.McpProxy = m.Config.ValueString()
	}
	if send(m.Metadata, was.Metadata) {
		in.Metadata = rawJSON(m.Metadata)
	}
	if send(m.GatewayID, was.GatewayID) {
		in.GatewayID = stringPtr(m.GatewayID)
	}
	if send(m.OAuthOnGateway, was.OAuthOnGateway) {
		v := m.OAuthOnGateway.ValueBool()
		in.OAuthOnGateway = &v
	}
	if send(m.Tools, was.Tools) {
		in.ToolSettings = toolSettingsInput(ctx, m, &diags)
	} else if prior != nil && m.Tools.IsNull() && isKnown(was.Tools) {
		// The map was removed from the configuration: hand every tool back.
		empty := map[string]client.ToolSetting{}
		in.ToolSettings = &empty
	}

	if send(m.Auth, was.Auth) {
		a, d := authOf(ctx, m.Auth)
		diags.Append(d...)
		if a != nil {
			in.AuthSettings = authInput(ctx, a, &diags)
		}
	}

	requestFields := [][2]attr.Value{
		{m.Headers, was.Headers}, {m.BaseURL, was.BaseURL}, {m.Settings, was.Settings},
		{m.TimeoutMs, was.TimeoutMs}, {m.MaxResponseChars, was.MaxResponseChars},
	}
	if !builtin {
		requestFields = append(requestFields,
			[2]attr.Value{m.DisableTools, was.DisableTools}, [2]attr.Value{m.DisableResources, was.DisableResources},
			[2]attr.Value{m.DisablePrompts, was.DisablePrompts}, [2]attr.Value{m.AutoSyncTools, was.AutoSyncTools},
			[2]attr.Value{m.LocalMcp, was.LocalMcp})
	}
	for _, f := range requestFields {
		if send(f[0], f[1]) {
			// Willow replaces the request settings of a Terraform-managed
			// server, so a write carries every known one, not just the change.
			in.RequestSettings = requestSettingsInput(ctx, m, builtin, &diags)
			break
		}
	}
	return in, diags
}

func authInput(ctx context.Context, a *mcpServerAuthModel, diags *diag.Diagnostics) *client.AuthSettings {
	out := &client.AuthSettings{AuthType: a.Type.ValueString()}
	if out.AuthType == "none" {
		return out
	}
	out.ClientID = stringPtr(a.ClientID)
	out.AuthURL = stringPtr(a.AuthURL)
	out.TokenURL = stringPtr(a.TokenURL)
	out.HowtoMarkdown = stringPtr(a.HowtoMarkdown)
	out.Client = rawJSON(a.Client)
	if isKnown(a.Scopes) {
		scopes := []string{}
		diags.Append(a.Scopes.ElementsAs(ctx, &scopes, false)...)
		out.Scopes = &scopes
	}
	if out.AuthType == "apiKey" {
		out.APIKey = stringPtr(a.APIKey)
		out.APIKeyResetDeadline = stringPtr(a.APIKeyReset)
	}
	return out
}

func requestSettingsInput(ctx context.Context, m mcpServerModel, builtin bool, diags *diag.Diagnostics) *client.RequestSettings {
	rs := &client.RequestSettings{BaseURL: stringPtr(m.BaseURL)}
	if isKnown(m.Headers) {
		values := map[string]string{}
		diags.Append(m.Headers.ElementsAs(ctx, &values, false)...)
		keys := make([]string, 0, len(values))
		for k := range values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		headers := make([]client.Header, 0, len(keys))
		for _, k := range keys {
			headers = append(headers, client.Header{Key: k, Value: values[k]})
		}
		rs.Headers = &headers
	}
	if isKnown(m.Settings) {
		settings := map[string]string{}
		diags.Append(m.Settings.ElementsAs(ctx, &settings, false)...)
		rs.Settings = &settings
	}
	if isKnown(m.TimeoutMs) {
		v := m.TimeoutMs.ValueInt64()
		rs.TimeoutMs = &v
	}
	if isKnown(m.MaxResponseChars) {
		v := m.MaxResponseChars.ValueInt64()
		rs.MaxResponseChars = &v
	}
	if !builtin {
		ps := &client.ProxySettings{
			DisableTools:     boolPtr(m.DisableTools),
			DisableResources: boolPtr(m.DisableResources),
			DisablePrompts:   boolPtr(m.DisablePrompts),
			AutoSyncTools:    boolPtr(m.AutoSyncTools),
			LocalMcp:         boolPtr(m.LocalMcp),
		}
		if *ps != (client.ProxySettings{}) {
			rs.ProxySettings = ps
		}
	}
	return rs
}

// apply copies the server's view into m, keeping write-only values from m and
// the values Willow returns masked or trimmed.
func (r *mcpServerResource) apply(ctx context.Context, s *client.McpServer, m *mcpServerModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(s.ID)
	m.Slug = types.StringValue(s.Slug)
	m.Name = keepTrimmed(m.Name, &s.Name)
	m.Description = keepTrimmed(m.Description, &s.Description)
	m.LogoURL = keepTrimmed(m.LogoURL, s.LogoURL)
	m.Status = types.StringValue(s.Status)
	m.Connector = types.StringValue(s.ConnectorID)
	m.GatewayID = stringOrNull(s.GatewayID)
	m.OAuthOnGateway = types.BoolValue(s.OAuthOnGateway)

	switch {
	case s.McpProxy == nil:
		m.Config = jsontypes.NewNormalizedNull()
	case isKnown(m.Config):
		m.Config = syncJSON(m.Config, []byte(*s.McpProxy))
	default:
		m.Config = compactJSON([]byte(*s.McpProxy))
	}

	emptyMetadata := len(s.Metadata) == 0 || string(s.Metadata) == "null" || string(s.Metadata) == "{}"
	switch {
	case isKnown(m.Metadata) && emptyMetadata && isEmptyJSONObject(m.Metadata.ValueString()):
		// Clearing writes {}, which Willow may store as null.
	case isKnown(m.Metadata):
		m.Metadata = syncJSON(m.Metadata, s.Metadata)
	case emptyMetadata:
		m.Metadata = jsontypes.NewNormalizedNull()
	default:
		m.Metadata = compactJSON(s.Metadata)
	}

	diags.Append(r.applyAuth(ctx, s.AuthSettings, m)...)

	rs := s.RequestSettings
	if rs == nil {
		rs = &client.RequestSettings{}
	}
	var remoteHeaders map[string]string
	if rs.Headers != nil {
		remoteHeaders = make(map[string]string, len(*rs.Headers))
		for _, h := range *rs.Headers {
			remoteHeaders[h.Key] = h.Value
		}
	}
	m.Headers = keepMaskedMap(ctx, m.Headers, remoteHeaders, &diags)
	var remoteSettings map[string]string
	if rs.Settings != nil {
		remoteSettings = *rs.Settings
	}
	m.Settings = keepMaskedMap(ctx, m.Settings, remoteSettings, &diags)
	// A connector server is seeded with an empty baseUrl.
	if rs.BaseURL != nil && *rs.BaseURL == "" && !isKnown(m.BaseURL) {
		m.BaseURL = types.StringNull()
	} else {
		m.BaseURL = keepTrimmed(m.BaseURL, rs.BaseURL)
	}
	m.TimeoutMs = int64OrNull(rs.TimeoutMs)
	m.MaxResponseChars = int64OrNull(rs.MaxResponseChars)

	ps := rs.ProxySettings
	if ps == nil {
		ps = &client.ProxySettings{}
	}
	m.DisableTools = types.BoolValue(boolOr(ps.DisableTools, false))
	m.DisableResources = types.BoolValue(boolOr(ps.DisableResources, false))
	m.DisablePrompts = types.BoolValue(boolOr(ps.DisablePrompts, false))
	m.AutoSyncTools = types.BoolValue(boolOr(ps.AutoSyncTools, false))
	m.LocalMcp = types.BoolValue(boolOr(ps.LocalMcp, false))

	// Only a configuration that manages tools reads them back, so a tool it
	// lists that Willow couldn't apply yet shows as drift and is retried.
	if isKnown(m.Tools) {
		m.Tools = toolsState(ctx, s.ToolSettings, m.Tools, &diags)
	} else {
		m.Tools = types.MapNull(mcpServerToolType)
	}
	return diags
}

func (r *mcpServerResource) applyAuth(ctx context.Context, a *client.AuthSettings, m *mcpServerModel) diag.Diagnostics {
	prior, diags := authOf(ctx, m.Auth)
	if a == nil || a.AuthType == "" || a.AuthType == "none" {
		var none *mcpServerAuthModel
		if prior != nil && prior.Type.ValueString() == "none" {
			none = &mcpServerAuthModel{
				Type: prior.Type, ClientID: types.StringNull(), AuthURL: types.StringNull(), TokenURL: types.StringNull(),
				HowtoMarkdown: types.StringNull(), Scopes: types.ListNull(types.StringType),
				Client: jsontypes.NewNormalizedNull(), APIKey: types.StringNull(), APIKeyReset: types.StringNull(),
			}
		}
		o, d := authObject(ctx, none)
		diags.Append(d...)
		m.Auth = o
		return diags
	}
	out := &mcpServerAuthModel{
		Type:        types.StringValue(a.AuthType),
		Scopes:      types.ListNull(types.StringType),
		Client:      jsontypes.NewNormalizedNull(),
		APIKey:      types.StringNull(),
		APIKeyReset: stringOrNull(a.APIKeyResetDeadline),
	}
	keep := mcpServerAuthModel{}
	if prior != nil {
		keep = *prior
		if isKnown(prior.Client) {
			out.Client = prior.Client
		}
		if isKnown(prior.APIKey) {
			out.APIKey = prior.APIKey
		}
	}
	out.ClientID = keepTrimmed(keep.ClientID, a.ClientID)
	out.AuthURL = keepTrimmed(keep.AuthURL, a.AuthURL)
	out.TokenURL = keepTrimmed(keep.TokenURL, a.TokenURL)
	out.HowtoMarkdown = keepTrimmed(keep.HowtoMarkdown, a.HowtoMarkdown)
	if a.Scopes != nil && len(*a.Scopes) > 0 {
		sv, d := types.ListValueFrom(ctx, types.StringType, *a.Scopes)
		diags.Append(d...)
		out.Scopes = sv
	} else if isKnown(keep.Scopes) && len(keep.Scopes.Elements()) == 0 {
		// Willow stores no scopes for an empty list.
		out.Scopes = keep.Scopes
	}
	o, d := authObject(ctx, out)
	diags.Append(d...)
	m.Auth = o
	return diags
}

func (r *mcpServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan mcpServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, diags := r.toInput(ctx, plan, nil)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	toolSettings := in.ToolSettings
	in.ToolSettings = nil
	slug, err := r.client.CreateMcpServer(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating MCP server failed", err.Error())
		return
	}
	if toolSettings != nil {
		if err := r.client.UpdateMcpServer(ctx, slug, client.McpServerInput{ToolSettings: toolSettings}); err != nil {
			// A failed create is replaced on the next apply, so take the
			// server back and let that apply create it again.
			delErr := r.takeBack(ctx, slug, plan.Status.ValueString())
			if delErr == nil {
				resp.Diagnostics.AddError("Setting the MCP server's tools failed",
					fmt.Sprintf("%s. The new server was removed, so the next apply creates it again.", err))
				return
			}
			resp.Diagnostics.AddError("Setting the MCP server's tools failed",
				fmt.Sprintf("%s. Removing the new server failed too (%s); the next apply replaces it.", err, delErr))
			plan.Slug = types.StringValue(slug)
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
	}
	server, err := r.client.GetMcpServer(ctx, slug)
	if err != nil {
		resp.Diagnostics.AddError("Reading created MCP server failed", err.Error())
		return
	}
	plannedTools := plan.Tools
	resp.Diagnostics.Append(r.apply(ctx, server, &plan)...)
	keepPlannedTools(plannedTools, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// takeBack deletes a server this create just made, even when an interrupt
// (Ctrl-C) is what made the create fail. Willow refuses to delete a published
// server, so it is unpublished first.
func (r *mcpServerResource) takeBack(ctx context.Context, slug, status string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), takeBackTimeout)
	defer cancel()
	if err := r.client.SetMcpServerStatus(ctx, slug, "draft"); err != nil {
		if client.IsNotFound(err) {
			return nil
		}
		return err
	}
	if err := r.client.DeleteMcpServer(ctx, slug, status); err != nil && !client.IsNotFound(err) {
		return err
	}
	return nil
}

func (r *mcpServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state mcpServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	server, err := r.client.GetMcpServer(ctx, state.Slug.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading MCP server failed", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, server, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *mcpServerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state mcpServerModel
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
	slug := plan.Slug.ValueString()
	if in.RequestSettings != nil && plan.Settings.IsUnknown() {
		// Willow drops the settings a write leaves out (it keeps headers), so
		// send its current ones; a masked value keeps the stored secret.
		current, err := r.client.GetMcpServer(ctx, slug)
		if err != nil {
			resp.Diagnostics.AddError("Reading MCP server before update failed", err.Error())
			return
		}
		if current.RequestSettings != nil {
			in.RequestSettings.Settings = current.RequestSettings.Settings
		}
	}
	if err := r.client.UpdateMcpServer(ctx, slug, in); err != nil {
		resp.Diagnostics.AddError("Updating MCP server failed", err.Error())
		return
	}
	server, err := r.client.GetMcpServer(ctx, slug)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated MCP server failed", err.Error())
		return
	}
	plannedTools := plan.Tools
	resp.Diagnostics.Append(r.apply(ctx, server, &plan)...)
	keepPlannedTools(plannedTools, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *mcpServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state mcpServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug := state.Slug.ValueString()
	server, err := r.client.GetMcpServer(ctx, slug)
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading MCP server before delete failed", err.Error())
		return
	}
	// Willow refuses to delete a published server.
	if server.Status == "active" {
		// Unpublishing merges a pending draft into the server, so publishing it
		// again after a failed delete would release edits nobody published.
		if server.DraftPending {
			resp.Diagnostics.AddError("MCP server has unpublished changes",
				fmt.Sprintf("MCP server %q has unpublished changes made in the dashboard. "+
					"Publish or discard them there, then delete it again.", slug))
			return
		}
		if err := r.client.SetMcpServerStatus(ctx, slug, "draft"); err != nil {
			resp.Diagnostics.AddError("Unpublishing MCP server before delete failed", err.Error())
			return
		}
	}
	if err := r.client.DeleteMcpServer(ctx, slug, server.Status); err != nil && !client.IsNotFound(err) {
		detail := err.Error()
		if server.Status == "active" {
			// The server stays, so it goes back to serving users, even when an
			// interrupt (Ctrl-C) is what made the delete fail.
			pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), republishTimeout)
			defer cancel()
			// Not found means the delete went through after all.
			if pubErr := r.client.SetMcpServerStatus(pubCtx, slug, "active"); pubErr != nil && !client.IsNotFound(pubErr) {
				detail += fmt.Sprintf(". The server was unpublished first and publishing it again failed too (%s); it is a draft now", pubErr)
			}
		}
		resp.Diagnostics.AddError("Deleting MCP server failed", detail)
	}
}

func (r *mcpServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	server, err := r.client.GetMcpServer(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Importing MCP server failed",
			fmt.Sprintf("Import an MCP server by its slug. %s", err.Error()))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), server.Slug)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), server.ID)...)
}

func (r *mcpServerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(r.planCreate(ctx, req)...)
		resp.Diagnostics.Append(r.planReplacedStatus(ctx, req, resp)...)
	} else {
		resp.Diagnostics.Append(r.planSlugChangeStatus(ctx, req)...)
		resp.Diagnostics.Append(r.planGateway(ctx, req, resp)...)
		for _, name := range []string{"name", "description", "logo_url"} {
			resp.Diagnostics.Append(planTrimmed(ctx, req, resp, path.Root(name))...)
		}
	}
	resp.Diagnostics.Append(r.planAuth(ctx, req, resp)...)
	// Last, as it depends on whether anything else changes.
	resp.Diagnostics.Append(r.planUnmanagedSecrets(ctx, req, resp)...)
}

// planUnmanagedSecrets has an update read back the headers and settings the
// configuration leaves out, rather than send those in state: Willow masks
// secret ones, so a secret kept in state can be out of date. A plan that
// changes nothing else stays empty.
func (r *mcpServerResource) planUnmanagedSecrets(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) diag.Diagnostics {
	var diags diag.Diagnostics
	if req.State.Raw.IsNull() || resp.Plan.Raw.Equal(req.State.Raw) {
		return diags
	}
	for _, name := range []string{"headers", "settings"} {
		var config, state types.Map
		p := path.Root(name)
		diags.Append(req.Config.GetAttribute(ctx, p, &config)...)
		diags.Append(req.State.GetAttribute(ctx, p, &state)...)
		if diags.HasError() {
			return diags
		}
		if config.IsNull() && len(state.Elements()) > 0 {
			diags.Append(resp.Plan.SetAttribute(ctx, p, types.MapUnknown(types.StringType))...)
		}
	}
	return diags
}

// planTrimmed keeps the stored value of a string Willow trims when the
// configuration differs from it only in surrounding whitespace, such as a
// heredoc's trailing newline after an import.
func planTrimmed(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, p path.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	var config, state types.String
	diags.Append(req.Config.GetAttribute(ctx, p, &config)...)
	diags.Append(req.State.GetAttribute(ctx, p, &state)...)
	if diags.HasError() || !isKnown(config) || !isKnown(state) || config.Equal(state) ||
		strings.TrimSpace(config.ValueString()) != strings.TrimSpace(state.ValueString()) {
		return diags
	}
	diags.Append(resp.Plan.SetAttribute(ctx, p, state)...)
	return diags
}

// planCreate checks what only a new server needs.
func (r *mcpServerResource) planCreate(ctx context.Context, req resource.ModifyPlanRequest) diag.Diagnostics {
	var diags diag.Diagnostics
	var connector types.String
	var config jsontypes.Normalized
	var auth types.Object
	diags.Append(req.Config.GetAttribute(ctx, path.Root("connector"), &connector)...)
	diags.Append(req.Config.GetAttribute(ctx, path.Root("config"), &config)...)
	diags.Append(req.Config.GetAttribute(ctx, path.Root("auth"), &auth)...)
	if diags.HasError() || connector.IsUnknown() {
		return diags
	}
	if !isBuiltin(connector) && config.IsNull() {
		diags.AddAttributeError(path.Root("config"), "config is required to create an MCP server",
			"Set config for a custom server, or set connector to create a built-in connector server such as kubernetes.")
	}
	if isBuiltin(connector) && auth.IsNull() {
		diags.AddAttributeError(path.Root("auth"), "Missing auth",
			"A built-in connector server needs auth: apiKey with api_key, or none for a connector without sign-in.")
	}
	return diags
}

// planReplacedStatus keeps the status of the server a create replaces under the
// same slug (taint, gateway or connector change), so a published one stays
// published instead of coming back as a draft. Terraform plans the create half
// of a replacement without the prior state, so the server is looked up by
// slug, and planned again during apply after the old server is deleted, so
// the status Delete removed is remembered. A server new to its slug is
// created as a draft, which the plan warns about.
func (r *mcpServerResource) planReplacedStatus(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) diag.Diagnostics {
	var diags diag.Diagnostics
	var status, slug types.String
	diags.Append(req.Config.GetAttribute(ctx, path.Root("status"), &status)...)
	diags.Append(req.Config.GetAttribute(ctx, path.Root("slug"), &slug)...)
	if diags.HasError() || !status.IsNull() || !isKnown(slug) || r.client == nil {
		return diags
	}
	replaced, found := r.client.DeletedMcpServerStatus(slug.ValueString())
	if !found {
		server, err := r.client.GetMcpServer(ctx, slug.ValueString())
		if client.IsNotFound(err) {
			diags.AddAttributeWarning(path.Root("status"), "The new MCP server is created as a draft",
				fmt.Sprintf("MCP server %q is created as a draft that users can't reach. "+
					"Set status = \"active\" to publish it.", slug.ValueString()))
			return diags
		}
		if err != nil {
			diags.AddError("Reading MCP server failed", err.Error())
			return diags
		}
		replaced = server.Status
	}
	diags.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.StringValue(replaced))...)
	return diags
}

// planSlugChangeStatus warns that a new slug creates a draft when the config
// leaves status out: the replacement can't find the published server it
// replaces under the new slug.
func (r *mcpServerResource) planSlugChangeStatus(ctx context.Context, req resource.ModifyPlanRequest) diag.Diagnostics {
	var diags diag.Diagnostics
	var configSlug, stateSlug, configStatus, stateStatus types.String
	diags.Append(req.Config.GetAttribute(ctx, path.Root("slug"), &configSlug)...)
	diags.Append(req.State.GetAttribute(ctx, path.Root("slug"), &stateSlug)...)
	diags.Append(req.Config.GetAttribute(ctx, path.Root("status"), &configStatus)...)
	diags.Append(req.State.GetAttribute(ctx, path.Root("status"), &stateStatus)...)
	if diags.HasError() || !isKnown(configSlug) || configSlug.Equal(stateSlug) ||
		!configStatus.IsNull() || stateStatus.ValueString() != "active" {
		return diags
	}
	diags.AddAttributeWarning(path.Root("status"), "The replacement MCP server is created as a draft",
		fmt.Sprintf("Changing slug from %q to %q replaces the published server with a new one, created as a draft "+
			"that users can't reach. Set status = \"active\" to publish it.", stateSlug.ValueString(), configSlug.ValueString()))
	return diags
}

// planAuth leaves the auth attributes the configuration doesn't set to be
// read back when the sign-in is new or changes type: the old type's values
// don't carry over.
func (r *mcpServerResource) planAuth(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) diag.Diagnostics {
	var diags diag.Diagnostics
	var configAuth types.Object
	var planType, stateType types.String
	authPath := path.Root("auth")
	diags.Append(req.Config.GetAttribute(ctx, authPath, &configAuth)...)
	if diags.HasError() || !isKnown(configAuth) {
		return diags
	}
	diags.Append(resp.Plan.GetAttribute(ctx, authPath.AtName("type"), &planType)...)
	if !req.State.Raw.IsNull() {
		var stateAuth types.Object
		diags.Append(req.State.GetAttribute(ctx, authPath, &stateAuth)...)
		if isKnown(stateAuth) {
			diags.Append(req.State.GetAttribute(ctx, authPath.AtName("type"), &stateType)...)
		}
	}
	if diags.HasError() || planType.Equal(stateType) {
		return diags
	}
	for _, name := range mcpServerAuthComputed {
		p := authPath.AtName(name)
		if name == "scopes" {
			var v types.List
			diags.Append(req.Config.GetAttribute(ctx, p, &v)...)
			if v.IsNull() {
				diags.Append(resp.Plan.SetAttribute(ctx, p, types.ListUnknown(types.StringType))...)
			}
			continue
		}
		var v types.String
		diags.Append(req.Config.GetAttribute(ctx, p, &v)...)
		if v.IsNull() {
			diags.Append(resp.Plan.SetAttribute(ctx, p, types.StringUnknown())...)
		}
	}
	return diags
}

// planGateway replaces the server when gateway_id moves it to another
// gateway. Naming the default gateway a server already runs on pins it in
// place, since its secrets are already encrypted for that gateway.
func (r *mcpServerResource) planGateway(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) diag.Diagnostics {
	var diags diag.Diagnostics
	var configGateway, stateGateway types.String
	diags.Append(req.Config.GetAttribute(ctx, path.Root("gateway_id"), &configGateway)...)
	diags.Append(req.State.GetAttribute(ctx, path.Root("gateway_id"), &stateGateway)...)
	if diags.HasError() || configGateway.IsNull() || configGateway.Equal(stateGateway) {
		return diags
	}
	if stateGateway.IsNull() && !configGateway.IsUnknown() && r.client != nil {
		gateways, err := r.client.ListGateways(ctx)
		if err != nil {
			diags.AddError("Reading gateways failed", err.Error())
			return diags
		}
		for _, g := range gateways {
			if g.IsDefaultRun && g.ID == configGateway.ValueString() {
				return diags
			}
		}
	}
	resp.RequiresReplace = append(resp.RequiresReplace, path.Root("gateway_id"))
	return diags
}

func (r *mcpServerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m mcpServerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, diags := authOf(ctx, m.Auth)
	resp.Diagnostics.Append(diags...)
	if a != nil && !a.Scopes.IsNull() && !a.Type.IsUnknown() && a.Type.ValueString() != "proxy-oauth" {
		resp.Diagnostics.AddAttributeError(path.Root("auth").AtName("scopes"), "Scopes need proxy-oauth",
			"auth.scopes is only for auth type proxy-oauth.")
	}
	if !isBuiltin(m.Connector) {
		return
	}
	if !m.Config.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("config"), "Conflicting MCP server settings",
			"A built-in connector server takes no config; remove config or connector.")
	}
	for name, v := range map[string]types.Bool{
		"disable_tools": m.DisableTools, "disable_resources": m.DisableResources, "disable_prompts": m.DisablePrompts,
		"auto_sync_tools": m.AutoSyncTools, "local_mcp": m.LocalMcp,
	} {
		if !v.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Custom server setting",
				name+" applies only to a custom server; remove it or connector.")
		}
	}
}
