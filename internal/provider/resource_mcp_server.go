package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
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

type mcpServerModel struct {
	ID               types.String         `tfsdk:"id"`
	Slug             types.String         `tfsdk:"slug"`
	Name             types.String         `tfsdk:"name"`
	Description      types.String         `tfsdk:"description"`
	LogoURL          types.String         `tfsdk:"logo_url"`
	Status           types.String         `tfsdk:"status"`
	Connector        types.String         `tfsdk:"connector"`
	Config           jsontypes.Normalized `tfsdk:"config"`
	Auth             *mcpServerAuthModel  `tfsdk:"auth"`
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
}

func (r *mcpServerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mcp_server"
}

func (r *mcpServerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An org-level MCP server: a custom (proxied) server, or a built-in connector server such as kubernetes. " +
			"Published servers are unpublished before they are destroyed.",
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
			"name": schema.StringAttribute{Required: true, Description: "Display name."},
			"description": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString(""),
			},
			"logo_url": schema.StringAttribute{Optional: true},
			"status": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("active"),
				Description: "active (published to users) or draft. Defaults to active.",
				Validators:  []validator.String{stringvalidator.OneOf("active", "draft")},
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
				Description: "Required for a custom server; leave out for a built-in connector server. " +
					"The MCP server definition as JSON, the same shape as an mcp.json entry " +
					"(for example jsonencode({ url = \"https://...\" }) or jsonencode({ command = \"npx\", args = [...] })). " +
					"Willow returns credentials in it (env values, URL query values, secret arguments) redacted, " +
					"so a credential changed outside Terraform is not detected.",
			},
			"auth": schema.SingleNestedAttribute{
				Optional: true,
				Description: "How users authenticate to the upstream server. Leave out for none. " +
					"Required when connector is set: apiKey, or none for a connector without sign-in.",
				Attributes: map[string]schema.Attribute{
					"type": schema.StringAttribute{
						Required:   true,
						Validators: []validator.String{stringvalidator.OneOf("none", "proxy-passthrough", "proxy-api-key", "proxy-oauth", "apiKey")},
						Description: "none, proxy-passthrough, proxy-api-key or proxy-oauth for a custom server; " +
							"apiKey for a built-in connector server that uses one org-shared key.",
					},
					"client_id":      schema.StringAttribute{Optional: true, Description: "OAuth client ID (proxy-oauth)."},
					"auth_url":       schema.StringAttribute{Optional: true, Description: "OAuth authorization URL (proxy-oauth)."},
					"token_url":      schema.StringAttribute{Optional: true, Description: "OAuth token URL (proxy-oauth)."},
					"howto_markdown": schema.StringAttribute{Optional: true, Description: "Instructions shown to users (proxy-api-key)."},
					"scopes": schema.ListAttribute{
						ElementType: types.StringType,
						Optional:    true,
						Computed:    true,
						Description: "OAuth scopes requested at sign-in (proxy-oauth). Left out, the server keeps the scopes it has, " +
							"so scopes set in the dashboard stay; set [] to clear them. With no scopes, Willow requests the scopes the server advertises.",
					},
					"client": schema.StringAttribute{
						CustomType: jsontypes.NormalizedType{},
						Optional:   true,
						Sensitive:  true,
						Description: "OAuth client registration as JSON, such as jsonencode({ client_secret = var.secret }) (proxy-oauth). " +
							"Write-only: Willow never returns it, so changes made outside Terraform are not detected.",
					},
					"api_key": schema.StringAttribute{
						Optional:  true,
						Sensitive: true,
						Description: "The org-shared key (apiKey), such as a Kubernetes service-account token. Write-only: Willow never returns it, " +
							"so a key changed in the dashboard is not detected. Left out, Willow keeps the stored key.",
					},
					"api_key_reset_deadline": schema.StringAttribute{
						Optional:    true,
						Description: "Date (ISO 8601) by which the key must be replaced; admins are alerted as it nears (apiKey).",
					},
				},
			},
			"headers": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Sensitive:   true,
				Description: "Headers sent to the upstream server. Willow returns secret values (auth, key and token headers) " +
					"masked, keeping the last 4 characters of values 16 or longer, so a secret changed outside Terraform " +
					"is detected only when those characters differ.",
			},
			"base_url": schema.StringAttribute{Optional: true},
			"settings": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Sensitive:   true,
				Description: "Connector settings. Secret-named values are returned masked, like secret headers.",
			},
			"timeout_ms":         schema.Int64Attribute{Optional: true, Description: "How long a tool call may go silent, in ms (max 600000)."},
			"max_response_chars": schema.Int64Attribute{Optional: true},
			"disable_tools":      boolDefault(false, "Hide the server's tools."),
			"disable_resources":  boolDefault(false, "Hide the server's resources."),
			"disable_prompts":    boolDefault(false, "Hide the server's prompts."),
			"auto_sync_tools":    boolDefault(true, "Keep the tool list in sync with the upstream server."),
			"local_mcp":          boolDefault(false, "Run the server on the user's machine (stdio) rather than the gateway."),
			"metadata": schema.StringAttribute{
				CustomType:  jsontypes.NormalizedType{},
				Optional:    true,
				Description: "Free-form metadata as a JSON object.",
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
		},
	}
}

func boolDefault(v bool, description string) schema.BoolAttribute {
	return schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(v), Description: description}
}

func (r *mcpServerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *mcpServerResource) toInput(ctx context.Context, m mcpServerModel) (client.McpServerInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	in := client.McpServerInput{
		Slug:        m.Slug.ValueString(),
		Name:        m.Name.ValueString(),
		Description: m.Description.ValueString(),
		LogoURL:     stringPtr(m.LogoURL),
		Status:      m.Status.ValueString(),
		McpProxy:    m.Config.ValueString(),
		Metadata:    rawJSON(m.Metadata),
	}
	builtin := !m.Connector.IsNull() && !m.Connector.IsUnknown() &&
		m.Connector.ValueString() != client.ProxyConnectorID
	if builtin {
		in.ConnectorID = m.Connector.ValueString()
	}
	// Explicit empty values clear anything set outside Terraform; a connector
	// server keeps the logo its connector seeded.
	if in.LogoURL == nil && !builtin {
		empty := ""
		in.LogoURL = &empty
	}
	if in.Metadata == nil {
		in.Metadata = []byte("null")
	}

	headers := map[string]string{}
	if !m.Headers.IsNull() && !m.Headers.IsUnknown() {
		diags.Append(m.Headers.ElementsAs(ctx, &headers, false)...)
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rs := &client.RequestSettings{
		Headers: make([]client.Header, 0, len(keys)),
		BaseURL: stringPtr(m.BaseURL),
	}
	// Proxy settings only apply to a custom server.
	if !builtin {
		rs.ProxySettings = &client.ProxySettings{
			DisableTools:     m.DisableTools.ValueBool(),
			DisableResources: m.DisableResources.ValueBool(),
			DisablePrompts:   m.DisablePrompts.ValueBool(),
			AutoSyncTools:    m.AutoSyncTools.ValueBool(),
			LocalMcp:         m.LocalMcp.ValueBool(),
		}
	}
	for _, k := range keys {
		rs.Headers = append(rs.Headers, client.Header{Key: k, Value: headers[k]})
	}
	if !m.Settings.IsNull() && !m.Settings.IsUnknown() {
		rs.Settings = map[string]string{}
		diags.Append(m.Settings.ElementsAs(ctx, &rs.Settings, false)...)
	}
	if !m.TimeoutMs.IsNull() && !m.TimeoutMs.IsUnknown() {
		v := m.TimeoutMs.ValueInt64()
		rs.TimeoutMs = &v
	}
	if !m.MaxResponseChars.IsNull() && !m.MaxResponseChars.IsUnknown() {
		v := m.MaxResponseChars.ValueInt64()
		rs.MaxResponseChars = &v
	}
	in.RequestSettings = rs

	if m.Auth != nil {
		in.AuthSettings = &client.AuthSettings{
			AuthType:      m.Auth.Type.ValueString(),
			ClientID:      stringPtr(m.Auth.ClientID),
			AuthURL:       stringPtr(m.Auth.AuthURL),
			TokenURL:      stringPtr(m.Auth.TokenURL),
			HowtoMarkdown: stringPtr(m.Auth.HowtoMarkdown),
			Client:        rawJSON(m.Auth.Client),
		}
		if !m.Auth.Scopes.IsNull() && !m.Auth.Scopes.IsUnknown() {
			diags.Append(m.Auth.Scopes.ElementsAs(ctx, &in.AuthSettings.Scopes, false)...)
		}
		if in.AuthSettings.AuthType == "apiKey" {
			in.AuthSettings.APIKey = stringPtr(m.Auth.APIKey)
			in.AuthSettings.APIKeyResetDeadline = stringPtr(m.Auth.APIKeyReset)
		}
		if in.AuthSettings.AuthType == "proxy-oauth" && in.AuthSettings.Client == nil {
			in.AuthSettings.Client = []byte("{}")
		}
	} else {
		in.AuthSettings = &client.AuthSettings{AuthType: "none"}
	}
	if !m.GatewayID.IsNull() && !m.GatewayID.IsUnknown() {
		v := m.GatewayID.ValueString()
		in.GatewayID = &v
	}
	if !m.OAuthOnGateway.IsNull() && !m.OAuthOnGateway.IsUnknown() {
		v := m.OAuthOnGateway.ValueBool()
		in.OAuthOnGateway = &v
	}
	return in, diags
}

// apply copies the server's view into m, keeping write-only values from m.
func (r *mcpServerResource) apply(ctx context.Context, s *client.McpServer, m *mcpServerModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(s.ID)
	m.Slug = types.StringValue(s.Slug)
	m.Name = types.StringValue(s.Name)
	m.Description = types.StringValue(s.Description)
	builtin := s.ConnectorID != client.ProxyConnectorID
	if (s.LogoURL != nil && *s.LogoURL != "" && !builtin) || !m.LogoURL.IsNull() {
		m.LogoURL = stringOrNull(s.LogoURL)
	}
	m.Status = types.StringValue(s.Status)
	m.Connector = types.StringValue(s.ConnectorID)
	m.GatewayID = stringOrNull(s.GatewayID)
	m.OAuthOnGateway = types.BoolValue(s.OAuthOnGateway)
	if s.McpProxy != nil {
		if m.Config.IsNull() || m.Config.IsUnknown() {
			m.Config = compactJSON([]byte(*s.McpProxy))
		} else {
			m.Config = syncJSON(m.Config, []byte(*s.McpProxy))
		}
	}
	if m.Metadata.IsNull() && len(s.Metadata) > 0 && string(s.Metadata) != "null" && string(s.Metadata) != "{}" {
		m.Metadata = compactJSON(s.Metadata)
	} else {
		m.Metadata = syncJSON(m.Metadata, s.Metadata)
	}

	if a := s.AuthSettings; a != nil && a.AuthType != "" && a.AuthType != "none" {
		prevClient := jsontypes.NewNormalizedNull()
		prevAPIKey := types.StringNull()
		if m.Auth != nil {
			prevClient = m.Auth.Client
			prevAPIKey = m.Auth.APIKey
		}
		scopes := types.ListNull(types.StringType)
		if m.Auth != nil && !m.Auth.Scopes.IsNull() && len(m.Auth.Scopes.Elements()) == 0 && len(a.Scopes) == 0 {
			// Willow stores no scopes for an empty list.
			scopes = m.Auth.Scopes
		} else if len(a.Scopes) > 0 {
			sv, d := types.ListValueFrom(ctx, types.StringType, a.Scopes)
			diags.Append(d...)
			scopes = sv
		}
		m.Auth = &mcpServerAuthModel{
			Type:          types.StringValue(a.AuthType),
			ClientID:      stringOrNull(a.ClientID),
			AuthURL:       stringOrNull(a.AuthURL),
			TokenURL:      stringOrNull(a.TokenURL),
			HowtoMarkdown: stringOrNull(a.HowtoMarkdown),
			Scopes:        scopes,
			Client:        prevClient,
			APIKey:        prevAPIKey,
			APIKeyReset:   stringOrNull(a.APIKeyResetDeadline),
		}
	} else if m.Auth != nil && m.Auth.Type.ValueString() != "none" {
		m.Auth = nil
	}

	rs := s.RequestSettings
	if rs == nil {
		rs = &client.RequestSettings{}
	}
	prevHeaders := map[string]string{}
	if !m.Headers.IsNull() && !m.Headers.IsUnknown() {
		diags.Append(m.Headers.ElementsAs(ctx, &prevHeaders, false)...)
	}
	if len(rs.Headers) == 0 && m.Headers.IsNull() {
		// keep null
	} else {
		headers := make(map[string]string, len(rs.Headers))
		for _, h := range rs.Headers {
			headers[h.Key] = keepHintedSecret(prevHeaders, h.Key, h.Value)
		}
		hv, d := types.MapValueFrom(ctx, types.StringType, headers)
		diags.Append(d...)
		m.Headers = hv
	}
	// A connector server is seeded with an empty baseUrl.
	if rs.BaseURL != nil && *rs.BaseURL == "" && m.BaseURL.IsNull() {
		m.BaseURL = types.StringNull()
	} else {
		m.BaseURL = stringOrNull(rs.BaseURL)
	}
	if len(rs.Settings) == 0 && m.Settings.IsNull() {
		// keep null
	} else {
		prevSettings := map[string]string{}
		if !m.Settings.IsNull() && !m.Settings.IsUnknown() {
			diags.Append(m.Settings.ElementsAs(ctx, &prevSettings, false)...)
		}
		settings := make(map[string]string, len(rs.Settings))
		for k, v := range rs.Settings {
			settings[k] = keepHintedSecret(prevSettings, k, v)
		}
		sv, d := types.MapValueFrom(ctx, types.StringType, settings)
		diags.Append(d...)
		m.Settings = sv
	}
	if rs.TimeoutMs != nil {
		m.TimeoutMs = types.Int64Value(*rs.TimeoutMs)
	} else {
		m.TimeoutMs = types.Int64Null()
	}
	if rs.MaxResponseChars != nil {
		m.MaxResponseChars = types.Int64Value(*rs.MaxResponseChars)
	} else {
		m.MaxResponseChars = types.Int64Null()
	}
	ps := rs.ProxySettings
	if ps == nil {
		ps = &client.ProxySettings{AutoSyncTools: true}
	}
	m.DisableTools = types.BoolValue(ps.DisableTools)
	m.DisableResources = types.BoolValue(ps.DisableResources)
	m.DisablePrompts = types.BoolValue(ps.DisablePrompts)
	m.AutoSyncTools = types.BoolValue(ps.AutoSyncTools)
	m.LocalMcp = types.BoolValue(ps.LocalMcp)
	return diags
}

func (r *mcpServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan mcpServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	builtin := !plan.Connector.IsNull() && !plan.Connector.IsUnknown() &&
		plan.Connector.ValueString() != client.ProxyConnectorID
	if plan.Config.IsNull() && !builtin {
		resp.Diagnostics.AddAttributeError(path.Root("config"), "config is required to create an MCP server",
			"Set config for a custom server, or set connector to create a built-in connector server such as kubernetes.")
		return
	}
	in, diags := r.toInput(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	slug, err := r.client.CreateMcpServer(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating MCP server failed", err.Error())
		return
	}
	server, err := r.client.GetMcpServer(ctx, slug)
	if err != nil {
		resp.Diagnostics.AddError("Reading created MCP server failed", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, server, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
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
	var plan mcpServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, diags := r.toInput(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	var stateGateway types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("gateway_id"), &stateGateway)...)
	if plan.GatewayID.Equal(stateGateway) {
		in.GatewayID = nil
	}
	slug := plan.Slug.ValueString()
	if err := r.client.UpdateMcpServer(ctx, slug, in); err != nil {
		resp.Diagnostics.AddError("Updating MCP server failed", err.Error())
		return
	}
	server, err := r.client.GetMcpServer(ctx, slug)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated MCP server failed", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(ctx, server, &plan)...)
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
		if err := r.client.SetMcpServerStatus(ctx, slug, "draft"); err != nil {
			resp.Diagnostics.AddError("Unpublishing MCP server before delete failed", err.Error())
			return
		}
	}
	if err := r.client.DeleteMcpServer(ctx, slug); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting MCP server failed", err.Error())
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
	resp.Diagnostics.Append(r.planScopes(ctx, req, resp)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(r.planGateway(ctx, req, resp)...)
	}
}

// planScopes keeps the stored scopes of a proxy-oauth server whose
// configuration leaves them out.
func (r *mcpServerResource) planScopes(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) diag.Diagnostics {
	var diags diag.Diagnostics
	var planType, stateType types.String
	var configScopes types.List
	scopesPath := path.Root("auth").AtName("scopes")
	diags.Append(req.Plan.GetAttribute(ctx, path.Root("auth").AtName("type"), &planType)...)
	diags.Append(req.Config.GetAttribute(ctx, scopesPath, &configScopes)...)
	if diags.HasError() || planType.IsNull() || !configScopes.IsNull() {
		return diags
	}
	scopes := types.ListNull(types.StringType)
	if !req.State.Raw.IsNull() {
		diags.Append(req.State.GetAttribute(ctx, path.Root("auth").AtName("type"), &stateType)...)
		if planType.ValueString() == "proxy-oauth" && stateType.ValueString() == "proxy-oauth" {
			diags.Append(req.State.GetAttribute(ctx, scopesPath, &scopes)...)
		}
	}
	diags.Append(resp.Plan.SetAttribute(ctx, scopesPath, scopes)...)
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
	if m.Auth != nil && !m.Auth.Scopes.IsNull() && !m.Auth.Type.IsUnknown() && m.Auth.Type.ValueString() != "proxy-oauth" {
		resp.Diagnostics.AddAttributeError(path.Root("auth").AtName("scopes"), "Scopes need proxy-oauth",
			"auth.scopes is only for auth type proxy-oauth.")
	}
	if m.Connector.IsNull() || m.Connector.IsUnknown() ||
		m.Connector.ValueString() == client.ProxyConnectorID {
		return
	}
	if !m.Config.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("config"), "Conflicting MCP server settings",
			"A built-in connector server takes no config; remove config or connector.")
	}
	if m.Auth == nil {
		resp.Diagnostics.AddAttributeError(path.Root("auth"), "Missing auth",
			"A built-in connector server needs auth: apiKey with api_key, or none for a connector without sign-in.")
	}
}
