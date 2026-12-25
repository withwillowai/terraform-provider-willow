package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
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
	// modifyPlan, when set, adjusts a create or update plan.
	modifyPlan func(ctx context.Context, c *client.Client, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse)
}

func (r *settingResource[M]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.modifyPlan == nil || r.client == nil || req.Plan.Raw.IsNull() {
		return
	}
	r.modifyPlan(ctx, r.client, req, resp)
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

// --- willow_sso ---

type ssoModel struct {
	ID          types.String         `tfsdk:"id"`
	Type        types.String         `tfsdk:"type"`
	OAuthConfig jsontypes.Normalized `tfsdk:"oauth_config"`
	EnforceSSO  types.Bool           `tfsdk:"enforce_sso"`
}

func NewSSOResource() resource.Resource {
	return &settingResource[ssoModel]{
		typeName: "sso",
		schema: schema.Schema{
			Description: "How admins sign in to the Willow console. Destroying it switches back to the built-in sign-in. " +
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
					CustomType: jsontypes.NormalizedType{}, Optional: true, Computed: true, Sensitive: true,
					Description: "JSON settings for the provider, as in Admin Settings > Authentication, such as " +
						"jsonencode({ clientId = \"...\", clientSecret = var.okta_secret, issuer = \"https://acme.okta.com\" }). " +
						"For saml: idpSsoUrl, idpEntityId and idpCertificate. A key left out keeps its stored value " +
						"while type stays the same; set it to null to remove it." + keptWhenLeftOut,
					PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				},
				"enforce_sso": keptBool("Require every admin to sign in with SSO. Needs a type other than default; " +
					"type = \"default\" turns it off unless this says otherwise. While it is on, switching type without the new " +
					"provider's oauth_config is refused, since no admin could sign in."),
			},
		},
		modifyPlan: func(ctx context.Context, _ *client.Client, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
			var planType, stateType types.String
			resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("type"), &planType)...)
			if planType.ValueString() == "default" {
				// Willow refuses enforcement without an SSO provider.
				var enforce types.Bool
				resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("enforce_sso"), &enforce)...)
				if enforce.IsNull() {
					resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("enforce_sso"), types.BoolValue(false))...)
				}
			}
			if req.State.Raw.IsNull() {
				return
			}
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("type"), &stateType)...)
			if !planType.Equal(stateType) {
				// Another provider's settings don't carry over.
				unknownWhereUnset(ctx, req, resp, map[string]attr.Value{"oauth_config": jsontypes.NewNormalizedUnknown()})
				var oauthConfig jsontypes.Normalized
				var enforce types.Bool
				resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("oauth_config"), &oauthConfig)...)
				resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, path.Root("enforce_sso"), &enforce)...)
				// A type only known at apply may be the current one; put checks it then.
				if !planType.IsUnknown() && oauthConfig.IsNull() && enforce.ValueBool() && planType.ValueString() != "default" {
					resp.Diagnostics.AddAttributeError(path.Root("oauth_config"), "SSO would lock admins out",
						ssoLockoutDetail(planType.ValueString()))
				}
			}
		},
		put: func(ctx context.Context, c *client.Client, plan, _ *ssoModel) diag.Diagnostics {
			// The API replaces the whole setting and turns enforcement off
			// when it isn't sent, so what the configuration leaves out is
			// sent as stored. Stored secrets come back as hints, which the
			// API swaps for the secret.
			current, err := c.GetSSO(ctx)
			if err != nil {
				return apiErr("Reading SSO settings failed", err)
			}
			enforce := current.EnforceSSO
			if isKnown(plan.EnforceSSO) {
				enforce = plan.EnforceSSO.ValueBool()
			}
			stored := json.RawMessage(`{}`)
			if current.Provider == plan.Type.ValueString() && len(current.OAuthConfig) > 0 {
				stored = current.OAuthConfig
			}
			config, err := mergeJSONObject(stored, rawJSON(plan.OAuthConfig))
			if err != nil {
				return apiErr("Invalid oauth_config", err)
			}
			if enforce && plan.Type.ValueString() != "default" && isEmptyObject(config) {
				var diags diag.Diagnostics
				diags.AddAttributeError(path.Root("oauth_config"), "SSO would lock admins out", ssoLockoutDetail(plan.Type.ValueString()))
				return diags
			}
			got, err := c.PutSSO(ctx, client.SSO{
				Provider:    plan.Type.ValueString(),
				OAuthConfig: config,
				EnforceSSO:  enforce,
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

func ssoLockoutDetail(typ string) string {
	return fmt.Sprintf("SSO is enforced, and switching to %s starts its settings from nothing, so no admin could sign in. "+
		"Set oauth_config for %s, or set enforce_sso = false.", typ, typ)
}

func applySSO(got *client.SSO, m *ssoModel) {
	m.Type = types.StringValue(got.Provider)
	m.EnforceSSO = types.BoolValue(got.EnforceSSO)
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
				"base_url":    aiKeptString("Endpoint for a custom or proxied provider."),
				"fast_model":  aiKeptString("Model for quick tasks."),
				"long_model":  aiKeptString("Model for longer, harder tasks."),
				"temperature": keptFloat64("Sampling temperature." + aiTypeResets),
				"max_tokens":  aiKeptInt64("Maximum tokens per answer."),
				"stream":      aiKeptBool("Stream answers."),
			},
		},
		modifyPlan: func(ctx context.Context, _ *client.Client, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
			if req.State.Raw.IsNull() {
				return
			}
			var planType, stateType types.String
			resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("type"), &planType)...)
			resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("type"), &stateType)...)
			if planType.Equal(stateType) {
				return
			}
			// Another provider's models don't carry over.
			unknownWhereUnset(ctx, req, resp, map[string]attr.Value{
				"base_url": types.StringUnknown(), "fast_model": types.StringUnknown(), "long_model": types.StringUnknown(),
				"temperature": types.Float64Unknown(), "max_tokens": types.Int64Unknown(), "stream": types.BoolUnknown(),
			})
		},
		put: func(ctx context.Context, c *client.Client, plan, state *aiProviderModel) diag.Diagnostics {
			// The API replaces the whole setting. What the configuration
			// leaves out is sent as stored, unless the provider changes.
			current := &client.AIProvider{}
			if !isKnown(plan.BaseURL) || !isKnown(plan.FastModel) || !isKnown(plan.LongModel) ||
				!isKnown(plan.Temperature) || !isKnown(plan.MaxTokens) || !isKnown(plan.Stream) {
				got, err := c.GetAIProvider(ctx)
				if err != nil {
					return apiErr("Reading AI provider failed", err)
				}
				if got.Provider == plan.Type.ValueString() {
					current = got
				}
			}
			got, err := c.PutAIProvider(ctx, client.AIProviderInput{
				Provider:    plan.Type.ValueString(),
				APIKey:      stringPtr(plan.APIKey),
				ClearAPIKey: plan.APIKey.IsNull() && !state.APIKey.IsNull(),
				BaseURL:     keptPtr(plan.BaseURL, current.BaseURL),
				FastModel:   keptPtr(plan.FastModel, current.FastModel),
				LongModel:   keptPtr(plan.LongModel, current.LongModel),
				Temperature: keptValue(plan.Temperature.ValueFloat64Pointer(), isKnown(plan.Temperature), current.Temperature),
				MaxTokens:   keptValue(plan.MaxTokens.ValueInt64Pointer(), isKnown(plan.MaxTokens), current.MaxTokens),
				Stream:      keptValue(plan.Stream.ValueBoolPointer(), isKnown(plan.Stream), current.Stream),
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
	m.BaseURL = keepTrimmed(m.BaseURL, got.BaseURL)
	m.FastModel = keepTrimmed(m.FastModel, got.FastModel)
	m.LongModel = keepTrimmed(m.LongModel, got.LongModel)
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
				"CrowdStrike, Panther, Google SecOps, S3, Artemis, Microsoft Sentinel or IBM QRadar. Manages the whole list; " +
				"destroying it removes every provider. When providers were already set in the dashboard, import them first " +
				"(terraform import willow_log_providers.<name> log_providers) so none is removed unseen. " +
				"The API token needs the admin:write scope.",
			Attributes: map[string]schema.Attribute{
				"transports": schema.StringAttribute{
					CustomType: jsontypes.NormalizedType{}, Required: true, Sensitive: true,
					Description: "JSON array of providers, each with a type and that provider's fields, such as " +
						"jsonencode([{ type = \"splunk\", host = \"splunk.acme.com\", token = var.splunk_token }]). " +
						"Secrets come back as hints, so one changed outside Terraform is detected only when its last " +
						"4 characters change, on secrets of 16 characters or more. A field a provider leaves out, such as " +
						"anonymous, events or content, keeps its stored value; set it to null to remove it.",
				},
			},
		},
		modifyPlan: func(ctx context.Context, c *client.Client, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
			if !req.State.Raw.IsNull() {
				return
			}
			current, err := c.GetLogProviders(ctx)
			if err != nil {
				resp.Diagnostics.Append(apiErr("Reading log providers failed", err)...)
				return
			}
			var stored []any
			if json.Unmarshal(current.Transports, &stored) == nil && len(stored) > 0 {
				resp.Diagnostics.AddError("Log providers already set",
					fmt.Sprintf("Willow already streams audit logs to %d provider(s) set outside Terraform, which this would replace. "+
						"Import them first with terraform import willow_log_providers.<name> log_providers, then edit the list.", len(stored)))
			}
		},
		put: func(ctx context.Context, c *client.Client, plan, _ *logProvidersModel) diag.Diagnostics {
			current, err := c.GetLogProviders(ctx)
			if err != nil {
				return apiErr("Reading log providers failed", err)
			}
			transports, err := keepTransportFields(rawJSON(plan.Transports), current.Transports)
			if err != nil {
				return apiErr("Invalid transports", err)
			}
			got, err := c.PutLogProviders(ctx, client.LogProviders{Transports: transports})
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
	return &settingResource[otlpExportModel]{
		typeName: "otlp_export",
		schema: schema.Schema{
			Description: "Forward a copy of the OpenTelemetry data Willow collects (from Claude Code, Codex, Cursor and others) " +
				"to your OTLP/HTTP backend, such as Coralogix. Destroying it turns forwarding off and removes the stored key. " +
				"The API token needs the admin:write scope.",
			Attributes: map[string]schema.Attribute{
				"enabled":  schema.BoolAttribute{Required: true},
				"endpoint": keptString("OTLP/HTTP base URL without the signal path, such as https://ingress.eu2.coralogix.com:443. Required when enabled."),
				"api_key": schema.StringAttribute{
					Optional: true, Sensitive: true,
					Description: "Bearer key for the endpoint. Write-only, like willow_ai_provider.api_key.",
				},
				"api_key_set": apiKeySetAttribute(),
				"headers": schema.MapAttribute{
					ElementType: types.StringType, Optional: true, Computed: true, Sensitive: true,
					Description:   "Extra headers on every export, such as CX-Application-Name; set {} to remove them." + keptWhenLeftOut,
					PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
				},
				"forward_traces":  keptBool("Forward traces. Willow's default is true."),
				"forward_metrics": keptBool("Forward metrics. Willow's default is true."),
				"forward_logs":    keptBool("Forward logs. Willow's default is true."),
				"preset":          keptString("coralogix or generic; only changes the setup guidance shown."),
			},
		},
		put: func(ctx context.Context, c *client.Client, plan, state *otlpExportModel) diag.Diagnostics {
			// The API replaces the whole setting; what the configuration
			// leaves out is sent as stored.
			var diags diag.Diagnostics
			current, err := c.GetOTLPExport(ctx)
			if err != nil {
				return apiErr("Reading OTLP export failed", err)
			}
			headers := current.Headers
			if isKnown(plan.Headers) {
				headers = map[string]string{}
				diags.Append(plan.Headers.ElementsAs(ctx, &headers, false)...)
				if diags.HasError() {
					return diags
				}
			}
			keptBool := func(v types.Bool, stored bool) bool {
				if isKnown(v) {
					return v.ValueBool()
				}
				return stored
			}
			got, err := c.PutOTLPExport(ctx, client.OTLPExportInput{
				Enabled:        plan.Enabled.ValueBool(),
				Endpoint:       keptPtr(plan.Endpoint, current.Endpoint),
				APIKey:         stringPtr(plan.APIKey),
				ClearAPIKey:    plan.APIKey.IsNull() && !state.APIKey.IsNull(),
				Headers:        headers,
				ForwardTraces:  keptBool(plan.ForwardTraces, current.ForwardTraces),
				ForwardMetrics: keptBool(plan.ForwardMetrics, current.ForwardMetrics),
				ForwardLogs:    keptBool(plan.ForwardLogs, current.ForwardLogs),
				Preset:         keptPtr(plan.Preset, current.Preset),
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
	m.Endpoint = keepTrimmed(m.Endpoint, got.Endpoint)
	m.APIKeySet = types.BoolValue(got.APIKeySet)
	if !got.APIKeySet {
		m.APIKey = types.StringNull()
	}
	m.ForwardTraces = types.BoolValue(got.ForwardTraces)
	m.ForwardMetrics = types.BoolValue(got.ForwardMetrics)
	m.ForwardLogs = types.BoolValue(got.ForwardLogs)
	m.Preset = keepTrimmed(m.Preset, got.Preset)
	remote := got.Headers
	if remote == nil {
		remote = map[string]string{}
	}
	headers, diags := types.MapValueFrom(ctx, types.StringType, remote)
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

const aiTypeResets = " Left out, Willow keeps its current value while type stays the same; a new type starts from Willow's default."

// aiKeptString, aiKeptInt64 and aiKeptBool are kept attributes of
// willow_ai_provider, described with aiTypeResets in place of keptWhenLeftOut.
func aiKeptString(description string) schema.StringAttribute {
	a := keptString("")
	a.Description = description + aiTypeResets
	return a
}

func aiKeptInt64(description string) schema.Int64Attribute {
	a := keptInt64("")
	a.Description = description + aiTypeResets
	return a
}

func aiKeptBool(description string) schema.BoolAttribute {
	a := keptBool("")
	a.Description = description + aiTypeResets
	return a
}

func keptFloat64(description string) schema.Float64Attribute {
	return schema.Float64Attribute{
		Optional: true, Computed: true,
		Description:   description,
		PlanModifiers: []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},
	}
}

// keptPtr is v, or stored when the configuration leaves v out.
func keptPtr(v types.String, stored *string) *string {
	if isKnown(v) {
		return stringPtr(v)
	}
	return stored
}

func keptValue[T any](v *T, known bool, stored *T) *T {
	if known {
		return v
	}
	return stored
}

// unknownWhereUnset plans each of values (attribute name to unknown value)
// that the configuration leaves out as unknown.
func unknownWhereUnset(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, values map[string]attr.Value) {
	for name, unknown := range values {
		p := path.Root(name)
		var configured attr.Value
		switch unknown.(type) {
		case types.String:
			var v types.String
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, p, &v)...)
			configured = v
		case types.Float64:
			var v types.Float64
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, p, &v)...)
			configured = v
		case types.Int64:
			var v types.Int64
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, p, &v)...)
			configured = v
		case types.Bool:
			var v types.Bool
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, p, &v)...)
			configured = v
		case jsontypes.Normalized:
			var v jsontypes.Normalized
			resp.Diagnostics.Append(req.Config.GetAttribute(ctx, p, &v)...)
			configured = v
		}
		if configured != nil && configured.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, unknown)...)
		}
	}
}

// mergeJSONObject returns stored with the keys of config on top. A null in
// config removes the key.
func mergeJSONObject(stored, config json.RawMessage) (json.RawMessage, error) {
	out := map[string]any{}
	if len(stored) > 0 && string(stored) != "null" {
		if err := json.Unmarshal(stored, &out); err != nil {
			return nil, err
		}
	}
	if len(config) > 0 {
		var top map[string]any
		if err := json.Unmarshal(config, &top); err != nil {
			return nil, fmt.Errorf("must be a JSON object")
		}
		for k, v := range top {
			if v == nil {
				delete(out, k)
			} else {
				out[k] = v
			}
		}
	}
	return json.Marshal(out)
}

// transportDestinationKeys name where a transport sends logs, as the API
// matches a stored transport when it restores secrets.
var transportDestinationKeys = []string{
	"provider", "url", "endpoint", "host", "domain", "bucket", "region", "issuer", "tenantId",
	"tokenEndpoint", "tokenUrl", "clientId", "appId", "installationId", "workspace", "customerId",
	"base_url", "webhook_url", "projectId", "instanceId",
}

// storedTransport returns the stored transport t is: the only unused one of
// its type sending to the destination t names, or, when t names none, the
// only unused one of its type. With onlyOfType, t and one stored transport
// are the only ones of their type, so t is that one with a new destination.
// Otherwise -1 for a new transport. Fields such as anonymous or index must
// never come from another destination, so a match that isn't unique is an
// error.
func storedTransport(t map[string]any, have []map[string]any, used map[int]bool, onlyOfType bool) (int, error) {
	var sameType, sameDestination []int
	for i, s := range have {
		if used[i] || s["type"] != t["type"] {
			continue
		}
		sameType = append(sameType, i)
		named, matches := false, true
		for _, k := range transportDestinationKeys {
			tv, tSet := t[k]
			if !tSet || tv == nil {
				continue
			}
			named = true
			if !reflect.DeepEqual(s[k], tv) {
				matches = false
			}
		}
		if named && matches {
			sameDestination = append(sameDestination, i)
		}
	}
	if !namesDestination(t) || (len(sameDestination) == 0 && onlyOfType && len(sameType) == 1) {
		sameDestination = sameType
	}
	switch len(sameDestination) {
	case 0:
		return -1, nil
	case 1:
		return sameDestination[0], nil
	}
	return -1, fmt.Errorf("%d stored %v providers match it; set the fields that tell them apart, such as url or host",
		len(sameDestination), t["type"])
}

func namesDestination(t map[string]any) bool {
	for _, k := range transportDestinationKeys {
		if v, set := t[k]; set && v != nil {
			return true
		}
	}
	return false
}

// keepTransportFields adds to each configured transport the stored fields it
// leaves out, taken from the stored transport with the same destination.
// Stored secrets come back as hints, which the API swaps for the secret. A
// null field is sent as left out.
func keepTransportFields(config, stored json.RawMessage) (json.RawMessage, error) {
	var want []map[string]any
	if err := json.Unmarshal(config, &want); err != nil {
		return nil, fmt.Errorf("must be a JSON array")
	}
	var have []map[string]any
	_ = json.Unmarshal(stored, &have)
	configured, storedOfType := map[any]int{}, map[any]int{}
	for _, t := range want {
		configured[t["type"]]++
	}
	for _, s := range have {
		storedOfType[s["type"]]++
	}
	used := map[int]bool{}
	for n, t := range want {
		onlyOfType := configured[t["type"]] == 1 && storedOfType[t["type"]] == 1
		i, err := storedTransport(t, have, used, onlyOfType)
		if err != nil {
			return nil, fmt.Errorf("transport %d: %w", n, err)
		}
		if i >= 0 {
			used[i] = true
			for k, v := range have[i] {
				if _, set := t[k]; !set {
					t[k] = v
				}
			}
		}
		for k, v := range t {
			if v == nil {
				delete(t, k)
			}
		}
	}
	return json.Marshal(want)
}
