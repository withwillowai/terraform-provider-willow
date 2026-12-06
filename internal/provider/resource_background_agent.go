package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                = &backgroundAgentResource{}
	_ resource.ResourceWithConfigure   = &backgroundAgentResource{}
	_ resource.ResourceWithImportState = &backgroundAgentResource{}
)

func NewBackgroundAgentResource() resource.Resource { return &backgroundAgentResource{} }

type backgroundAgentResource struct{ client *client.Client }

type backgroundAgentModel struct {
	ID               types.String         `tfsdk:"id"`
	Slug             types.String         `tfsdk:"slug"`
	Name             types.String         `tfsdk:"name"`
	Description      types.String         `tfsdk:"description"`
	ShortDescription types.String         `tfsdk:"short_description"`
	Icon             types.String         `tfsdk:"icon"`
	Status           types.String         `tfsdk:"status"`
	OwnerIDs         types.Set            `tfsdk:"owner_ids"`
	Platform         types.String         `tfsdk:"platform"`
	PlatformConfig   jsontypes.Normalized `tfsdk:"platform_config"`
	Capabilities     jsontypes.Normalized `tfsdk:"capabilities"`
	Triggers         jsontypes.Normalized `tfsdk:"triggers"`
	Settings         jsontypes.Normalized `tfsdk:"settings"`
	Secret           types.String         `tfsdk:"secret"`
}

// emptyCapabilities clears the lists a removed capabilities attribute set:
// the API keeps any list a request leaves out.
var emptyCapabilities = json.RawMessage(`{"tools":[],"skills":[],"rules":[]}`)

func (r *backgroundAgentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_background_agent"
}

func (r *backgroundAgentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	jsonAttr := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{CustomType: jsontypes.NormalizedType{}, Optional: true, Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "A background agent: an AI agent that runs on Willow with the tools, skills and rules you give it, " +
			"triggered on a schedule, from Slack, email, webhooks or the API. " +
			"Nested settings take the same JSON as the Background Agents API, so anything the API accepts can be managed.",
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
			"description":       schema.StringAttribute{Optional: true},
			"short_description": schema.StringAttribute{Optional: true},
			"icon":              schema.StringAttribute{Optional: true, Description: "Emoji or image URL."},
			"status": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("active"),
				Validators:  []validator.String{stringvalidator.OneOf("active", "disabled")},
				Description: "active or disabled. Defaults to active.",
			},
			"owner_ids": schema.SetAttribute{
				ElementType: types.StringType, Optional: true,
				Description: "Willow user IDs of the agent's owners. Left unset, owners are managed in the dashboard.",
			},
			"platform": schema.StringAttribute{
				Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description:   "Where the agent runs, such as custom (Willow's runtime, the default) or another supported platform.",
			},
			"platform_config": jsonAttr("JSON configuration for the platform, such as jsonencode({ model = \"...\", system_prompt = \"...\" })."),
			"capabilities": jsonAttr("JSON object of what the agent can use: { tools = [...], skills = [...], rules = [...] }. " +
				"Each list replaces the stored one; removing the attribute clears all three."),
			"triggers": jsonAttr("JSON array of triggers: { id, type, name, enabled, message, schedule = { frequency, hour, day_of_week, cron, timezone } }. " +
				"Removing the attribute removes every trigger."),
			"settings": jsonAttr("JSON object of agent settings (access, budget, limits, memory, git_proxy, agent_modes, ...). " +
				"The API merges settings, so a key you remove keeps its last value until you set it explicitly."),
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

func (r *backgroundAgentResource) toInput(ctx context.Context, plan, state backgroundAgentModel) (client.BackgroundAgentInput, bool) {
	in := client.BackgroundAgentInput{
		Name:             plan.Name.ValueString(),
		Slug:             plan.Slug.ValueString(),
		Description:      clearedString(plan.Description, state.Description),
		ShortDescription: clearedString(plan.ShortDescription, state.ShortDescription),
		Icon:             clearedString(plan.Icon, state.Icon),
		Platform:         plan.Platform.ValueString(),
		PlatformConfig:   rawJSON(plan.PlatformConfig),
		Capabilities:     rawJSON(plan.Capabilities),
		Triggers:         rawJSON(plan.Triggers),
		Settings:         rawJSON(plan.Settings),
	}
	if plan.Platform.IsUnknown() {
		in.Platform = ""
	}
	if in.Capabilities == nil && !state.Capabilities.IsNull() {
		in.Capabilities = emptyCapabilities
	}
	if in.Triggers == nil && !state.Triggers.IsNull() {
		in.Triggers = json.RawMessage("[]")
	}
	owners, diags := stringsOfSet(ctx, plan.OwnerIDs)
	if diags.HasError() {
		return in, false
	}
	if owners == nil && !state.OwnerIDs.IsNull() {
		owners = []string{}
	}
	if owners != nil {
		in.OwnerIDs = &owners
	}
	return in, true
}

// clearedString sends "" for a value removed from config, so the API clears
// it instead of keeping it.
func clearedString(plan, state types.String) *string {
	if p := stringPtr(plan); p != nil {
		return p
	}
	if !state.IsNull() && !state.IsUnknown() {
		empty := ""
		return &empty
	}
	return nil
}

func optionalString(remote *string, current types.String) types.String {
	if remote != nil && *remote != "" || !current.IsNull() {
		return stringOrNull(remote)
	}
	return current
}

func syncOptionalJSON(current jsontypes.Normalized, remote json.RawMessage) jsontypes.Normalized {
	if current.IsNull() || current.IsUnknown() {
		return jsontypes.NewNormalizedNull()
	}
	return syncJSON(current, remote)
}

func (r *backgroundAgentResource) apply(ctx context.Context, a *client.BackgroundAgent, m *backgroundAgentModel) bool {
	m.ID = types.StringValue(a.ID)
	m.Slug = types.StringValue(a.Slug)
	m.Name = types.StringValue(a.Name)
	m.Description = optionalString(a.Description, m.Description)
	m.ShortDescription = optionalString(a.ShortDescription, m.ShortDescription)
	m.Icon = optionalString(a.Icon, m.Icon)
	m.Status = types.StringValue(a.Status)
	m.Platform = types.StringValue(a.Platform)
	if !m.OwnerIDs.IsNull() {
		owners, diags := setOfStrings(ctx, a.OwnerIDs)
		if diags.HasError() {
			return false
		}
		m.OwnerIDs = owners
	}
	m.PlatformConfig = syncOptionalJSON(m.PlatformConfig, a.PlatformConfig)
	m.Capabilities = syncOptionalJSON(m.Capabilities, a.Capabilities)
	m.Triggers = syncOptionalJSON(m.Triggers, a.Triggers)
	m.Settings = syncOptionalJSON(m.Settings, a.Settings)
	return true
}

func (r *backgroundAgentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan backgroundAgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in, ok := r.toInput(ctx, plan, backgroundAgentModel{})
	if !ok {
		resp.Diagnostics.AddError("Invalid owner_ids", "owner_ids must be a set of strings")
		return
	}
	created, err := r.client.CreateBackgroundAgent(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating background agent failed", err.Error())
		return
	}
	plan.Secret = types.StringValue(created.Secret)
	plan.ID = types.StringValue(created.ID)
	agent := created
	// The create endpoint has no status; an agent always starts active.
	if plan.Status.ValueString() != created.Status {
		agent, err = r.client.UpdateBackgroundAgent(ctx, created.ID, client.BackgroundAgentInput{Status: plan.Status.ValueString()})
		if err != nil {
			resp.Diagnostics.AddError("Setting background agent status failed", err.Error())
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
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
	in, ok := r.toInput(ctx, plan, state)
	if !ok {
		resp.Diagnostics.AddError("Invalid owner_ids", "owner_ids must be a set of strings")
		return
	}
	in.Status = plan.Status.ValueString()
	agent, err := r.client.UpdateBackgroundAgent(ctx, state.ID.ValueString(), in)
	if err != nil {
		resp.Diagnostics.AddError("Updating background agent failed", err.Error())
		return
	}
	if !r.apply(ctx, agent, &plan) {
		resp.Diagnostics.AddError("Reading background agent failed", "owner_ids could not be read")
		return
	}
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
	// Imported in full so the first plan shows what Willow stores, ready to
	// copy into the configuration.
	for attr, raw := range map[string]json.RawMessage{
		"platform_config": agent.PlatformConfig,
		"capabilities":    agent.Capabilities,
		"triggers":        agent.Triggers,
		"settings":        agent.Settings,
	} {
		v := compactJSON(raw)
		if s := v.ValueString(); s == "" || s == "null" || s == "[]" || s == "{}" {
			continue
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attr), v)...)
	}
}
