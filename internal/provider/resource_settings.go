package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

// settingResource is an organization-wide setting: there is exactly one, so
// create and update both replace it, destroy puts it back to its default, and
// import takes any ID.
type settingResource[M any] struct {
	client   *client.Client
	typeName string
	schema   schema.Schema
	// put sends plan (state is the zero value on create) and records the
	// result in plan.
	put func(ctx context.Context, c *client.Client, plan, state *M) diag.Diagnostics
	// read refreshes state from the API.
	read func(ctx context.Context, c *client.Client, state *M) diag.Diagnostics
	// reset restores the setting's default on destroy.
	reset func(ctx context.Context, c *client.Client) error
}

func (r *settingResource[M]) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.typeName
}

func (r *settingResource[M]) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.schema
	resp.Schema.Attributes["id"] = schema.StringAttribute{
		Computed:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		Description:   "Always " + r.typeName + ": there is one per organization.",
	}
}

func (r *settingResource[M]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *settingResource[M]) save(ctx context.Context, plan tfsdk.Plan, prior *tfsdk.State, out *tfsdk.State, diags *diag.Diagnostics) {
	var p, s M
	diags.Append(plan.Get(ctx, &p)...)
	if prior != nil {
		diags.Append(prior.Get(ctx, &s)...)
	}
	if diags.HasError() {
		return
	}
	diags.Append(r.put(ctx, r.client, &p, &s)...)
	if diags.HasError() {
		return
	}
	diags.Append(out.Set(ctx, &p)...)
	diags.Append(out.SetAttribute(ctx, path.Root("id"), r.typeName)...)
}

func (r *settingResource[M]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.save(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *settingResource[M]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.save(ctx, req.Plan, &req.State, &resp.State, &resp.Diagnostics)
}

func (r *settingResource[M]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(r.read(ctx, r.client, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *settingResource[M]) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if err := r.reset(ctx, r.client); err != nil {
		resp.Diagnostics.AddError("Resetting "+r.typeName+" failed", err.Error())
	}
}

func (r *settingResource[M]) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), r.typeName)...)
}

func apiErr(summary string, err error) diag.Diagnostics {
	var d diag.Diagnostics
	d.AddError(summary, err.Error())
	return d
}

// keepCase keeps the configured spelling of an email the API stores in
// another case, so it doesn't show as a change.
func keepCase(current types.String, remote *string) types.String {
	if remote != nil && !current.IsNull() && !current.IsUnknown() && equalFoldValue(current, *remote) {
		return current
	}
	return stringOrNull(remote)
}

// --- willow_sso ---

type ssoModel struct {
	ID              types.String         `tfsdk:"id"`
	Type            types.String         `tfsdk:"type"`
	OAuthConfig     jsontypes.Normalized `tfsdk:"oauth_config"`
	EnforceSSO      types.Bool           `tfsdk:"enforce_sso"`
	BreakGlassEmail types.String         `tfsdk:"break_glass_email"`
}

func NewSSOResource() resource.Resource {
	return &settingResource[ssoModel]{
		typeName: "sso",
		schema: schema.Schema{
			Description: "How admins sign in to the Willow console. Enforcing SSO requires break_glass_email: an owner " +
				"who can still sign in with a password or Google/GitHub if the identity provider breaks, so a bad " +
				"configuration can't lock the organization out. Destroying it switches back to the built-in sign-in. " +
				identityScopeNote,
			Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Required: true,
					Validators: []validator.String{stringvalidator.OneOf(
						"default", "google", "auth0", "okta", "azure", "keycloak", "jumpcloud", "adfs", "onelogin", "github", "saml",
					)},
					Description: "default (Willow's built-in sign-in), google, auth0, okta, azure, keycloak, jumpcloud, adfs, onelogin, github or saml.",
				},
				"oauth_config": schema.StringAttribute{
					CustomType: jsontypes.NormalizedType{}, Optional: true, Sensitive: true,
					Description: "JSON settings for the provider, as in Admin Settings > Authentication, such as " +
						"jsonencode({ clientId = \"...\", clientSecret = var.okta_secret, issuer = \"https://acme.okta.com\" }). " +
						"For saml: idpSsoUrl, idpEntityId and idpCertificate.",
				},
				"enforce_sso": schema.BoolAttribute{
					Optional: true, Computed: true, Default: booldefault.StaticBool(false),
					Description: "Require SSO for every admin except break_glass_email. Needs a type other than default.",
				},
				"break_glass_email": schema.StringAttribute{
					Optional: true,
					Description: "Email of an owner who may sign in without SSO. Required when enforce_sso is true. " +
						"Willow won't delete or demote this admin while it is set.",
				},
			},
		},
		put: func(ctx context.Context, c *client.Client, plan, _ *ssoModel) diag.Diagnostics {
			got, err := c.PutSSO(ctx, client.SSO{
				Provider:        plan.Type.ValueString(),
				OAuthConfig:     rawJSON(plan.OAuthConfig),
				EnforceSSO:      plan.EnforceSSO.ValueBool(),
				BreakGlassEmail: stringPtr(plan.BreakGlassEmail),
			})
			if err != nil {
				return apiErr("Saving SSO settings failed", err)
			}
			applySSO(got, plan)
			return nil
		},
		read: func(ctx context.Context, c *client.Client, state *ssoModel) diag.Diagnostics {
			got, err := c.GetSSO(ctx)
			if err != nil {
				return apiErr("Reading SSO settings failed", err)
			}
			applySSO(got, state)
			return nil
		},
		reset: func(ctx context.Context, c *client.Client) error {
			_, err := c.PutSSO(ctx, client.SSO{Provider: "default", OAuthConfig: json.RawMessage(`{}`)})
			return err
		},
	}
}

func applySSO(got *client.SSO, m *ssoModel) {
	m.Type = types.StringValue(got.Provider)
	m.EnforceSSO = types.BoolValue(got.EnforceSSO)
	m.BreakGlassEmail = keepCase(m.BreakGlassEmail, got.BreakGlassEmail)
	if m.OAuthConfig.IsNull() && isEmptyObject(got.OAuthConfig) {
		return
	}
	if m.OAuthConfig.IsNull() || m.OAuthConfig.IsUnknown() {
		m.OAuthConfig = compactJSON(got.OAuthConfig)
		return
	}
	m.OAuthConfig = syncJSON(m.OAuthConfig, got.OAuthConfig)
}

func isEmptyObject(raw json.RawMessage) bool {
	var v map[string]any
	return len(raw) == 0 || string(raw) == "null" || (json.Unmarshal(raw, &v) == nil && len(v) == 0)
}

// --- willow_ai_provider ---

type aiProviderModel struct {
	ID          types.String  `tfsdk:"id"`
	Type        types.String  `tfsdk:"type"`
	APIKey      types.String  `tfsdk:"api_key"`
	APIKeySet   types.Bool    `tfsdk:"api_key_set"`
	BaseURL     types.String  `tfsdk:"base_url"`
	FastModel   types.String  `tfsdk:"fast_model"`
	LongModel   types.String  `tfsdk:"long_model"`
	Temperature types.Float64 `tfsdk:"temperature"`
	MaxTokens   types.Int64   `tfsdk:"max_tokens"`
	Stream      types.Bool    `tfsdk:"stream"`
}

func NewAIProviderResource() resource.Resource {
	return &settingResource[aiProviderModel]{
		typeName: "ai_provider",
		schema: schema.Schema{
			Description: "Bring your own AI: the model provider and key Willow's AI features use instead of Willow's. " +
				"Destroying it switches back to Willow's default and removes the stored key. The API token needs the admin:write scope.",
			Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Required:    true,
					Validators:  []validator.String{stringvalidator.OneOf("default", "openai", "anthropic", "google", "custom")},
					Description: "default (Willow's), openai, anthropic, google, or custom (an OpenAI-compatible base_url).",
				},
				"api_key": schema.StringAttribute{
					Optional: true, Sensitive: true,
					Description: "API key for the provider. Write-only: Willow never returns it, so a key changed outside " +
						"Terraform isn't detected, only a removed one. Removing the attribute removes the stored key.",
				},
				"api_key_set": apiKeySetAttribute(),
				"base_url":    schema.StringAttribute{Optional: true, Description: "Endpoint for a custom or proxied provider."},
				"fast_model":  schema.StringAttribute{Optional: true, Description: "Model for quick tasks."},
				"long_model":  schema.StringAttribute{Optional: true, Description: "Model for longer, harder tasks."},
				"temperature": schema.Float64Attribute{Optional: true},
				"max_tokens":  schema.Int64Attribute{Optional: true},
				"stream":      schema.BoolAttribute{Optional: true},
			},
		},
		put: func(ctx context.Context, c *client.Client, plan, state *aiProviderModel) diag.Diagnostics {
			got, err := c.PutAIProvider(ctx, client.AIProviderInput{
				Provider:    plan.Type.ValueString(),
				APIKey:      stringPtr(plan.APIKey),
				ClearAPIKey: plan.APIKey.IsNull() && !state.APIKey.IsNull(),
				BaseURL:     stringPtr(plan.BaseURL),
				FastModel:   stringPtr(plan.FastModel),
				LongModel:   stringPtr(plan.LongModel),
				Temperature: plan.Temperature.ValueFloat64Pointer(),
				MaxTokens:   plan.MaxTokens.ValueInt64Pointer(),
				Stream:      plan.Stream.ValueBoolPointer(),
			})
			if err != nil {
				return apiErr("Saving AI provider failed", err)
			}
			applyAIProvider(got, plan)
			return nil
		},
		read: func(ctx context.Context, c *client.Client, state *aiProviderModel) diag.Diagnostics {
			got, err := c.GetAIProvider(ctx)
			if err != nil {
				return apiErr("Reading AI provider failed", err)
			}
			applyAIProvider(got, state)
			return nil
		},
		reset: func(ctx context.Context, c *client.Client) error {
			_, err := c.PutAIProvider(ctx, client.AIProviderInput{Provider: "default", ClearAPIKey: true})
			return err
		},
	}
}

func applyAIProvider(got *client.AIProvider, m *aiProviderModel) {
	m.Type = types.StringValue(got.Provider)
	m.APIKeySet = types.BoolValue(got.APIKeySet)
	if !got.APIKeySet {
		m.APIKey = types.StringNull()
	}
	m.BaseURL = stringOrNull(got.BaseURL)
	m.FastModel = stringOrNull(got.FastModel)
	m.LongModel = stringOrNull(got.LongModel)
	m.Temperature = types.Float64PointerValue(got.Temperature)
	m.MaxTokens = types.Int64PointerValue(got.MaxTokens)
	m.Stream = types.BoolPointerValue(got.Stream)
}

// --- willow_log_providers ---

type logProvidersModel struct {
	ID         types.String         `tfsdk:"id"`
	Transports jsontypes.Normalized `tfsdk:"transports"`
}

func NewLogProvidersResource() resource.Resource {
	return &settingResource[logProvidersModel]{
		typeName: "log_providers",
		schema: schema.Schema{
			Description: "Where Willow streams audit logs (Admin Settings > Log Providers): Splunk, Loki, Coralogix, a webhook, " +
				"CrowdStrike, Panther, Google SecOps, S3, Artemis or Microsoft Sentinel. Manages the whole list; " +
				"destroying it removes every provider. The API token needs the admin:write scope.",
			Attributes: map[string]schema.Attribute{
				"transports": schema.StringAttribute{
					CustomType: jsontypes.NormalizedType{}, Required: true, Sensitive: true,
					Description: "JSON array of providers, each with a type and that provider's fields, such as " +
						"jsonencode([{ type = \"splunk\", host = \"splunk.acme.com\", token = var.splunk_token }]). " +
						"Secrets come back as hints, so one changed outside Terraform is detected only when its last " +
						"4 characters change, on secrets of 16 characters or more.",
				},
			},
		},
		put: func(ctx context.Context, c *client.Client, plan, _ *logProvidersModel) diag.Diagnostics {
			got, err := c.PutLogProviders(ctx, client.LogProviders{Transports: rawJSON(plan.Transports)})
			if err != nil {
				return apiErr("Saving log providers failed", err)
			}
			plan.Transports = syncJSON(plan.Transports, got.Transports)
			return nil
		},
		read: func(ctx context.Context, c *client.Client, state *logProvidersModel) diag.Diagnostics {
			got, err := c.GetLogProviders(ctx)
			if err != nil {
				return apiErr("Reading log providers failed", err)
			}
			if state.Transports.IsNull() || state.Transports.IsUnknown() {
				state.Transports = compactJSON(got.Transports)
			} else {
				state.Transports = syncJSON(state.Transports, got.Transports)
			}
			return nil
		},
		reset: func(ctx context.Context, c *client.Client) error {
			_, err := c.PutLogProviders(ctx, client.LogProviders{Transports: json.RawMessage(`[]`)})
			return err
		},
	}
}

// --- willow_otlp_export ---

type otlpExportModel struct {
	ID             types.String `tfsdk:"id"`
	Enabled        types.Bool   `tfsdk:"enabled"`
	Endpoint       types.String `tfsdk:"endpoint"`
	APIKey         types.String `tfsdk:"api_key"`
	APIKeySet      types.Bool   `tfsdk:"api_key_set"`
	Headers        types.Map    `tfsdk:"headers"`
	ForwardTraces  types.Bool   `tfsdk:"forward_traces"`
	ForwardMetrics types.Bool   `tfsdk:"forward_metrics"`
	ForwardLogs    types.Bool   `tfsdk:"forward_logs"`
	Preset         types.String `tfsdk:"preset"`
}

func NewOTLPExportResource() resource.Resource {
	trueByDefault := func(desc string) schema.BoolAttribute {
		return schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: desc}
	}
	return &settingResource[otlpExportModel]{
		typeName: "otlp_export",
		schema: schema.Schema{
			Description: "Forward a copy of the OpenTelemetry data Willow collects (from Claude Code, Codex, Cursor and others) " +
				"to your OTLP/HTTP backend, such as Coralogix. Destroying it turns forwarding off and removes the stored key. " +
				"The API token needs the admin:write scope.",
			Attributes: map[string]schema.Attribute{
				"enabled": schema.BoolAttribute{Required: true},
				"endpoint": schema.StringAttribute{
					Optional:    true,
					Description: "OTLP/HTTP base URL without the signal path, such as https://ingress.eu2.coralogix.com:443. Required when enabled.",
				},
				"api_key": schema.StringAttribute{
					Optional: true, Sensitive: true,
					Description: "Bearer key for the endpoint. Write-only, like willow_ai_provider.api_key.",
				},
				"api_key_set": apiKeySetAttribute(),
				"headers": schema.MapAttribute{
					ElementType: types.StringType, Optional: true,
					Description: "Extra headers on every export, such as CX-Application-Name.",
				},
				"forward_traces":  trueByDefault("Forward traces. Defaults to true."),
				"forward_metrics": trueByDefault("Forward metrics. Defaults to true."),
				"forward_logs":    trueByDefault("Forward logs. Defaults to true."),
				"preset":          schema.StringAttribute{Optional: true, Description: "coralogix or generic; only changes the setup guidance shown."},
			},
		},
		put: func(ctx context.Context, c *client.Client, plan, state *otlpExportModel) diag.Diagnostics {
			var diags diag.Diagnostics
			headers := map[string]string{}
			if !plan.Headers.IsNull() && !plan.Headers.IsUnknown() {
				diags.Append(plan.Headers.ElementsAs(ctx, &headers, false)...)
				if diags.HasError() {
					return diags
				}
			}
			got, err := c.PutOTLPExport(ctx, client.OTLPExportInput{
				Enabled:        plan.Enabled.ValueBool(),
				Endpoint:       stringPtr(plan.Endpoint),
				APIKey:         stringPtr(plan.APIKey),
				ClearAPIKey:    plan.APIKey.IsNull() && !state.APIKey.IsNull(),
				Headers:        headers,
				ForwardTraces:  plan.ForwardTraces.ValueBool(),
				ForwardMetrics: plan.ForwardMetrics.ValueBool(),
				ForwardLogs:    plan.ForwardLogs.ValueBool(),
				Preset:         stringPtr(plan.Preset),
			})
			if err != nil {
				return apiErr("Saving OTLP export failed", err)
			}
			return applyOTLPExport(ctx, got, plan)
		},
		read: func(ctx context.Context, c *client.Client, state *otlpExportModel) diag.Diagnostics {
			got, err := c.GetOTLPExport(ctx)
			if err != nil {
				return apiErr("Reading OTLP export failed", err)
			}
			return applyOTLPExport(ctx, got, state)
		},
		reset: func(ctx context.Context, c *client.Client) error {
			_, err := c.PutOTLPExport(ctx, client.OTLPExportInput{
				ClearAPIKey: true, ForwardTraces: true, ForwardMetrics: true, ForwardLogs: true,
			})
			return err
		},
	}
}

func applyOTLPExport(ctx context.Context, got *client.OTLPExport, m *otlpExportModel) diag.Diagnostics {
	m.Enabled = types.BoolValue(got.Enabled)
	m.Endpoint = stringOrNull(got.Endpoint)
	m.APIKeySet = types.BoolValue(got.APIKeySet)
	if !got.APIKeySet {
		m.APIKey = types.StringNull()
	}
	m.ForwardTraces = types.BoolValue(got.ForwardTraces)
	m.ForwardMetrics = types.BoolValue(got.ForwardMetrics)
	m.ForwardLogs = types.BoolValue(got.ForwardLogs)
	m.Preset = stringOrNull(got.Preset)
	if len(got.Headers) == 0 && m.Headers.IsNull() {
		return nil
	}
	headers, diags := types.MapValueFrom(ctx, types.StringType, got.Headers)
	m.Headers = headers
	return diags
}

func apiKeySetAttribute() schema.BoolAttribute {
	return schema.BoolAttribute{
		Computed:      true,
		PlanModifiers: []planmodifier.Bool{apiKeySetModifier{}},
		Description:   "Whether Willow has a key stored.",
	}
}

// apiKeySetModifier keeps api_key_set from the state unless api_key is being
// added or removed, so unrelated changes don't show it as unknown.
type apiKeySetModifier struct{}

func (apiKeySetModifier) Description(context.Context) string {
	return "Unchanged unless api_key is added or removed."
}

func (m apiKeySetModifier) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (apiKeySetModifier) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if req.StateValue.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var planned, prior types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("api_key"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("api_key"), &prior)...)
	if !planned.IsUnknown() && planned.IsNull() == prior.IsNull() {
		resp.PlanValue = req.StateValue
	}
}
