package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                   = &backgroundAgentResource{}
	_ resource.ResourceWithConfigure      = &backgroundAgentResource{}
	_ resource.ResourceWithImportState    = &backgroundAgentResource{}
	_ resource.ResourceWithValidateConfig = &backgroundAgentResource{}
)

func NewBackgroundAgentResource() resource.Resource { return &backgroundAgentResource{} }

type backgroundAgentResource struct{ client *client.Client }

type backgroundAgentModel struct {
	ID                    types.String         `tfsdk:"id"`
	Slug                  types.String         `tfsdk:"slug"`
	Name                  types.String         `tfsdk:"name"`
	Description           types.String         `tfsdk:"description"`
	ShortDescription      types.String         `tfsdk:"short_description"`
	Icon                  types.String         `tfsdk:"icon"`
	Status                types.String         `tfsdk:"status"`
	OwnerIDs              types.Set            `tfsdk:"owner_ids"`
	Platform              types.String         `tfsdk:"platform"`
	PlatformConfig        jsontypes.Normalized `tfsdk:"platform_config"`
	Capabilities          jsontypes.Normalized `tfsdk:"capabilities"`
	Triggers              jsontypes.Normalized `tfsdk:"triggers"`
	Settings              jsontypes.Normalized `tfsdk:"settings"`
	WebhookSecretsWO      types.Map            `tfsdk:"webhook_secrets_wo"`
	WebhookSecretsVersion types.Int64          `tfsdk:"webhook_secrets_wo_version"`
	Secret                types.String         `tfsdk:"secret"`
}

const (
	triggerSecretPrefix     = "trigger:"
	destinationSecretPrefix = "output_destination:"
)

func (r *backgroundAgentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_background_agent"
}

func (r *backgroundAgentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keptJSON := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{
			CustomType: jsontypes.NormalizedType{}, Optional: true, Computed: true,
			Description:   desc + keptWhenLeftOut,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		Description: "A background agent: an AI agent that runs on Willow with the tools, skills and rules you give it, " +
			"triggered on a schedule, from Slack, email, webhooks or the API. " +
			"Nested settings take the same JSON as the Background Agents API, so anything the API accepts can be managed. " +
			"Terraform edits the deployed agent directly, also with the Agent Drafts beta on; " +
			"a draft started in the dashboard stays pending. An attribute left out is not managed: the agent keeps its current value.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required:      true,
				Validators:    []validator.String{slugValidator()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Description:   "Unique identifier, lowercase with hyphens. Changing it creates a new agent.",
			},
			"name":              schema.StringAttribute{Required: true},
			"description":       keptString("Description; set \"\" to clear it."),
			"short_description": keptString("One-line description; set \"\" to clear it."),
			"icon":              keptString("Emoji or image URL; set \"\" to clear it."),
			"status": schema.StringAttribute{
				Optional: true, Computed: true,
				Validators: []validator.String{stringvalidator.OneOf("active", "disabled")},
				Description: "active or disabled. A new agent starts as Willow creates it: active, or waiting for approval " +
					"when the organization reviews new agents. While it waits, a configured status stays in the plan (only an approver " +
					"can move it) and the next apply after the approval sets it." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"owner_ids": schema.SetAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				Description:   "Willow user IDs of the agent's owners." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"platform": schema.StringAttribute{
				Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description:   "Where the agent runs, such as custom (Willow's runtime, the default) or another supported platform.",
			},
			"platform_config": keptJSON("JSON configuration for the platform, such as jsonencode({ model = \"...\", system_prompt = \"...\" })."),
			"capabilities": keptJSON("JSON object of what the agent can use: { tools = [...], skills = [...], rules = [...] }. " +
				"Each list replaces the stored one; set a list to [] to clear it."),
			"triggers": keptJSON("JSON array of triggers: { id, type, name, enabled, message, schedule = { frequency, hour, day_of_week, cron, timezone } }. " +
				"Set jsonencode([]) to remove every trigger. Put webhook signing secrets in webhook_secrets_wo, not here."),
			"settings": keptJSON("JSON object of agent settings (access, budget, limits, memory, git_proxy, agent_modes, output_destinations, ...). " +
				"The API merges settings, so a key you remove keeps its last value until you set it explicitly. " +
				"Put output destination secrets in webhook_secrets_wo, not here."),
			"webhook_secrets_wo": schema.MapAttribute{
				ElementType: types.StringType, Optional: true, Sensitive: true, WriteOnly: true,
				Description: "Signing secrets, never stored in plan or state (Terraform 1.11 or later). Keys are " +
					"\"trigger:<trigger id>\" for a webhook trigger and \"output_destination:<destination id>\" for an output destination. " +
					"Sent on create, for a trigger or output destination the apply adds, and whenever webhook_secrets_wo_version changes; " +
					"Willow keeps a stored secret otherwise, so bump the version to rotate one.",
			},
			"webhook_secrets_wo_version": schema.Int64Attribute{
				Optional:    true,
				Description: "Change this to send webhook_secrets_wo again, for example after rotating a secret.",
			},
			"secret": schema.StringAttribute{
				Computed: true, Sensitive: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description:   "The agent's API secret for invoking it. Willow returns it only on create, so it is null after terraform import.",
			},
		},
	}
}

func (r *backgroundAgentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

// ValidateConfig keeps secrets out of the JSON attributes, which are stored in
// plan and state and which Willow never returns.
func (r *backgroundAgentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m backgroundAgentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if isKnown(m.Triggers) {
		var triggers []map[string]any
		if json.Unmarshal([]byte(m.Triggers.ValueString()), &triggers) == nil {
			for _, t := range triggers {
				if wh, _ := t["webhook"].(map[string]any); wh != nil {
					if s, _ := wh["secret"].(string); s != "" {
						resp.Diagnostics.AddAttributeError(path.Root("triggers"), "Secret in triggers",
							fmt.Sprintf("Move the secret of trigger %q to webhook_secrets_wo[\"%s%v\"]: triggers is stored in plaintext.", t["id"], triggerSecretPrefix, t["id"]))
					}
				}
			}
		}
	}
	if isKnown(m.Settings) {
		var settings struct {
			Destinations []map[string]any `json:"output_destinations"`
		}
		if json.Unmarshal([]byte(m.Settings.ValueString()), &settings) == nil {
			for _, d := range settings.Destinations {
				if s, _ := d["secret"].(string); s != "" {
					resp.Diagnostics.AddAttributeError(path.Root("settings"), "Secret in settings",
						fmt.Sprintf("Move the secret of output destination %q to webhook_secrets_wo[\"%s%v\"]: settings is stored in plaintext.", d["id"], destinationSecretPrefix, d["id"]))
				}
			}
		}
	}
	if isKnown(m.WebhookSecretsWO) {
		for key := range m.WebhookSecretsWO.Elements() {
			if !strings.HasPrefix(key, triggerSecretPrefix) && !strings.HasPrefix(key, destinationSecretPrefix) {
				resp.Diagnostics.AddAttributeError(path.Root("webhook_secrets_wo"), "Unknown secret key",
					fmt.Sprintf("%q must start with %q or %q.", key, triggerSecretPrefix, destinationSecretPrefix))
			}
		}
	}
}

// toInput returns the write for plan: with a prior state, only what changed.
func (r *backgroundAgentResource) toInput(ctx context.Context, plan backgroundAgentModel, prior *backgroundAgentModel) (client.BackgroundAgentInput, error) {
	was := backgroundAgentModel{}
	if prior != nil {
		was = *prior
	}
	send := func(p, s attr.Value) bool { return isKnown(p) && (prior == nil || !p.Equal(s)) }
	var in client.BackgroundAgentInput
	if send(plan.Name, was.Name) {
		in.Name = plan.Name.ValueString()
	}
	if prior == nil {
		in.Slug = plan.Slug.ValueString()
	}
	if send(plan.Description, was.Description) {
		in.Description = stringPtr(plan.Description)
	}
	if send(plan.ShortDescription, was.ShortDescription) {
		in.ShortDescription = stringPtr(plan.ShortDescription)
	}
	if send(plan.Icon, was.Icon) {
		in.Icon = stringPtr(plan.Icon)
	}
	if send(plan.Status, was.Status) {
		in.Status = plan.Status.ValueString()
	}
	if send(plan.Platform, was.Platform) {
		in.Platform = plan.Platform.ValueString()
	}
	if send(plan.PlatformConfig, was.PlatformConfig) {
		in.PlatformConfig = rawJSON(plan.PlatformConfig)
	}
	if send(plan.Capabilities, was.Capabilities) {
		in.Capabilities = rawJSON(plan.Capabilities)
	}
	if send(plan.Triggers, was.Triggers) {
		in.Triggers = rawJSON(plan.Triggers)
	}
	if send(plan.Settings, was.Settings) {
		in.Settings = rawJSON(plan.Settings)
	}
	if send(plan.OwnerIDs, was.OwnerIDs) {
		owners, diags := stringsOfSet(ctx, plan.OwnerIDs)
		if diags.HasError() {
			return in, fmt.Errorf("owner_ids must be a set of strings")
		}
		in.OwnerIDs = &owners
	}
	return in, nil
}

// withSecrets adds secrets to the triggers and output destinations in, taking
// either from plan when in doesn't send them.
func withSecrets(in *client.BackgroundAgentInput, plan backgroundAgentModel, secrets map[string]string) error {
	if len(secrets) == 0 {
		return nil
	}
	used := map[string]bool{}
	var triggerSecrets, destinationSecrets bool
	for key := range secrets {
		triggerSecrets = triggerSecrets || strings.HasPrefix(key, triggerSecretPrefix)
		destinationSecrets = destinationSecrets || strings.HasPrefix(key, destinationSecretPrefix)
	}
	if triggerSecrets {
		raw := in.Triggers
		if raw == nil {
			raw = rawJSON(plan.Triggers)
		}
		var triggers []map[string]any
		if err := json.Unmarshal(raw, &triggers); err != nil {
			return fmt.Errorf("webhook_secrets_wo names triggers, but triggers is not a JSON array of triggers")
		}
		for _, t := range triggers {
			key := fmt.Sprint(triggerSecretPrefix, t["id"])
			secret, ok := secrets[key]
			if !ok {
				continue
			}
			wh, _ := t["webhook"].(map[string]any)
			if wh == nil {
				return fmt.Errorf("%s: trigger %v has no webhook settings to sign", key, t["id"])
			}
			wh["secret"] = secret
			used[key] = true
		}
		out, _ := json.Marshal(triggers)
		in.Triggers = out
	}
	if destinationSecrets {
		raw := in.Settings
		if raw == nil {
			raw = rawJSON(plan.Settings)
		}
		var settings map[string]any
		if err := json.Unmarshal(raw, &settings); err != nil || settings == nil {
			return fmt.Errorf("webhook_secrets_wo names output destinations, but settings has none")
		}
		destinations, _ := settings["output_destinations"].([]any)
		for _, d := range destinations {
			dm, _ := d.(map[string]any)
			key := fmt.Sprint(destinationSecretPrefix, dm["id"])
			if secret, ok := secrets[key]; ok {
				dm["secret"] = secret
				used[key] = true
			}
		}
		if in.Settings == nil {
			// Settings merge, so the destinations alone leave the rest as is.
			settings = map[string]any{"output_destinations": destinations}
		}
		out, _ := json.Marshal(settings)
		in.Settings = out
	}
	for key := range secrets {
		if !used[key] {
			return fmt.Errorf("webhook_secrets_wo: no trigger or output destination matches %q", key)
		}
	}
	return nil
}

// secretsOf reads webhook_secrets_wo, which only the configuration has.
func secretsOf(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) map[string]string {
	var v types.Map
	diags.Append(config.GetAttribute(ctx, path.Root("webhook_secrets_wo"), &v)...)
	if !isKnown(v) {
		return nil
	}
	out := map[string]string{}
	diags.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

func syncKeptJSON(current jsontypes.Normalized, remote json.RawMessage) jsontypes.Normalized {
	if len(remote) == 0 || string(remote) == "null" {
		var want any
		if isKnown(current) && json.Unmarshal([]byte(current.ValueString()), &want) == nil && isEmptyJSON(want) {
			return current
		}
		return jsontypes.NewNormalizedNull()
	}
	if !isKnown(current) {
		return compactJSON(remote)
	}
	return syncJSON(current, remote)
}

// withoutLastRun drops what Willow writes into a trigger each time it runs.
func withoutLastRun(raw json.RawMessage) json.RawMessage {
	var triggers []map[string]json.RawMessage
	if json.Unmarshal(raw, &triggers) != nil || triggers == nil {
		return raw
	}
	for _, t := range triggers {
		delete(t, "last_run_at")
	}
	out, err := json.Marshal(triggers)
	if err != nil {
		return raw
	}
	return out
}

// keepUnsent gives each attribute the update didn't send its planned value:
// Willow may have changed it since the plan, and the next refresh reads that.
func keepUnsent(m *backgroundAgentModel, planned, prior backgroundAgentModel) {
	keep := func(dst *types.String, p, s types.String) {
		if isKnown(p) && p.Equal(s) {
			*dst = p
		}
	}
	keepJSON := func(dst *jsontypes.Normalized, p, s jsontypes.Normalized) {
		if isKnown(p) && p.Equal(s) {
			*dst = p
		}
	}
	keep(&m.Description, planned.Description, prior.Description)
	keep(&m.ShortDescription, planned.ShortDescription, prior.ShortDescription)
	keep(&m.Icon, planned.Icon, prior.Icon)
	keep(&m.Status, planned.Status, prior.Status)
	keep(&m.Platform, planned.Platform, prior.Platform)
	keepJSON(&m.PlatformConfig, planned.PlatformConfig, prior.PlatformConfig)
	keepJSON(&m.Capabilities, planned.Capabilities, prior.Capabilities)
	keepJSON(&m.Triggers, planned.Triggers, prior.Triggers)
	keepJSON(&m.Settings, planned.Settings, prior.Settings)
	if isKnown(planned.OwnerIDs) && planned.OwnerIDs.Equal(prior.OwnerIDs) {
		m.OwnerIDs = planned.OwnerIDs
	}
}

// secretIDs returns the webhook_secrets_wo keys of the triggers and output
// destinations m has.
func secretIDs(m backgroundAgentModel) map[string]bool {
	ids := map[string]bool{}
	var triggers []map[string]any
	if isKnown(m.Triggers) && json.Unmarshal([]byte(m.Triggers.ValueString()), &triggers) == nil {
		for _, t := range triggers {
			ids[fmt.Sprint(triggerSecretPrefix, t["id"])] = true
		}
	}
	var settings struct {
		Destinations []map[string]any `json:"output_destinations"`
	}
	if isKnown(m.Settings) && json.Unmarshal([]byte(m.Settings.ValueString()), &settings) == nil {
		for _, d := range settings.Destinations {
			ids[fmt.Sprint(destinationSecretPrefix, d["id"])] = true
		}
	}
	return ids
}

// awaitingApproval is the status of an agent an organization that reviews new
// agents hasn't approved yet.
const awaitingApproval = "pending_approval"

const draftedByOldWillow = "This Willow version doesn't support Terraform edits of an agent with the Agent Drafts beta on, " +
	"so it saved the edit as an unpublished draft. Publish the draft in the dashboard, " +
	"or update Willow and apply again."

func (r *backgroundAgentResource) apply(ctx context.Context, a *client.BackgroundAgent, m *backgroundAgentModel) bool {
	m.ID = types.StringValue(a.ID)
	m.Slug = types.StringValue(a.Slug)
	m.Name = types.StringValue(a.Name)
	m.Description = keepTrimmed(m.Description, a.Description)
	m.ShortDescription = keepTrimmed(m.ShortDescription, a.ShortDescription)
	m.Icon = keepTrimmed(m.Icon, a.Icon)
	// A configured status stands while the agent awaits approval: only an
	// approver can move it, so a plan to change it could only fail.
	if a.Status != awaitingApproval || !isKnown(m.Status) {
		m.Status = types.StringValue(a.Status)
	}
	m.Platform = types.StringValue(a.Platform)
	owners, diags := setOfStrings(ctx, a.OwnerIDs)
	if diags.HasError() {
		return false
	}
	m.OwnerIDs = owners
	m.PlatformConfig = syncKeptJSON(m.PlatformConfig, a.PlatformConfig)
	m.Capabilities = syncKeptJSON(m.Capabilities, a.Capabilities)
	m.Triggers = syncKeptJSON(m.Triggers, withoutLastRun(a.Triggers))
	m.Settings = syncKeptJSON(m.Settings, a.Settings)
	m.WebhookSecretsWO = types.MapNull(types.StringType)
	return true
}

func (r *backgroundAgentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan backgroundAgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	secrets := secretsOf(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	in, err := r.toInput(ctx, plan, nil)
	if err == nil {
		err = withSecrets(&in, plan, secrets)
	}
	if err != nil {
		resp.Diagnostics.AddError("Invalid background agent", err.Error())
		return
	}
	// The create endpoint takes no status. An agent meant to start disabled
	// gets its triggers with the status, so none fires while it is active.
	var follow client.BackgroundAgentInput
	if in.Status != "" {
		follow.Status, in.Status = in.Status, ""
		if follow.Status == "disabled" {
			follow.Triggers, in.Triggers = in.Triggers, nil
		}
	}
	created, err := r.client.CreateBackgroundAgent(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating background agent failed", err.Error())
		return
	}
	plan.Secret = types.StringValue(created.Secret)
	agent := created
	if created.Status == awaitingApproval && follow.Status != "" {
		// Only an approver moves a requested agent; the next apply after the
		// approval sets the configured status.
		resp.Diagnostics.AddWarning("Background agent awaits approval",
			fmt.Sprintf("The organization reviews new agents, so %s waits for an approver. It becomes active once approved; "+
				"Terraform then sets status = %q if that differs.", created.Slug, follow.Status))
		follow.Status = ""
	}
	if follow.Triggers != nil || (follow.Status != "" && follow.Status != created.Status) {
		agent, err = r.client.UpdateBackgroundAgent(ctx, created.ID, follow)
		if err == nil && agent.ShowsDraft() {
			err = fmt.Errorf("%s", draftedByOldWillow)
		}
		if err != nil {
			// A failed create is replaced on the next apply, so take the
			// agent back and let that apply create it again.
			if delErr := r.client.DeleteBackgroundAgent(ctx, created.ID); delErr != nil && !client.IsNotFound(delErr) {
				resp.Diagnostics.AddError("Setting background agent status failed",
					fmt.Sprintf("%s. Removing the new agent failed too (%s); the next apply replaces it.", err, delErr))
				plan.ID = types.StringValue(created.ID)
				r.apply(ctx, created, &plan)
				resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
				return
			}
			resp.Diagnostics.AddError("Setting background agent status failed",
				fmt.Sprintf("%s. The new agent was removed, so the next apply creates it again.", err))
			return
		}
	}
	if !r.apply(ctx, agent, &plan) {
		resp.Diagnostics.AddError("Reading background agent failed", "owner_ids could not be read")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *backgroundAgentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state backgroundAgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	agent, err := r.client.GetBackgroundAgent(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading background agent failed", err.Error())
		return
	}
	if agent.Status == awaitingApproval && isKnown(state.Status) && state.Status.ValueString() != awaitingApproval {
		resp.Diagnostics.AddWarning("Background agent awaits approval",
			fmt.Sprintf("%s waits for an approver, so it doesn't run yet. Terraform sets status = %q after the approval if that differs.",
				agent.Slug, state.Status.ValueString()))
	}
	if agent.ShowsDraft() {
		resp.Diagnostics.AddWarning("Background agent read shows its draft",
			"This Willow version shows the agent's unpublished Agent Drafts draft instead of the deployed agent, "+
				"so Terraform compares the configuration with the draft. Update Willow to compare it with the deployed agent.")
	}
	if !r.apply(ctx, agent, &state) {
		resp.Diagnostics.AddError("Reading background agent failed", "owner_ids could not be read")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *backgroundAgentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state backgroundAgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	secrets := secretsOf(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Without a new version only the secrets of new triggers and output
	// destinations are sent: they have no stored secret to keep.
	if plan.WebhookSecretsVersion.Equal(state.WebhookSecretsVersion) {
		known := secretIDs(state)
		for key := range secrets {
			if known[key] {
				delete(secrets, key)
			}
		}
	}
	in, err := r.toInput(ctx, plan, &state)
	if err == nil {
		err = withSecrets(&in, plan, secrets)
	}
	if err != nil {
		resp.Diagnostics.AddError("Invalid background agent", err.Error())
		return
	}
	agent, err := r.client.UpdateBackgroundAgent(ctx, state.ID.ValueString(), in)
	if err != nil {
		resp.Diagnostics.AddError("Updating background agent failed", err.Error())
		return
	}
	if agent.ShowsDraft() {
		resp.Diagnostics.AddError("Background agent edit saved as a draft", draftedByOldWillow)
		return
	}
	planned := plan
	plan.Secret = state.Secret
	if !r.apply(ctx, agent, &plan) {
		resp.Diagnostics.AddError("Reading background agent failed", "owner_ids could not be read")
		return
	}
	keepUnsent(&plan, planned, state)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *backgroundAgentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state backgroundAgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteBackgroundAgent(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting background agent failed", err.Error())
	}
}

// ImportState accepts an agent ID or slug.
func (r *backgroundAgentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var agent *client.BackgroundAgent
	var err error
	if uuidPattern.MatchString(req.ID) {
		agent, err = r.client.GetBackgroundAgent(ctx, req.ID)
	} else {
		agent, err = r.client.GetBackgroundAgentBySlug(ctx, req.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Importing background agent failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), agent.ID)...)
}
