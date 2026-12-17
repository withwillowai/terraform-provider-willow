package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                = &guardResource{}
	_ resource.ResourceWithConfigure   = &guardResource{}
	_ resource.ResourceWithImportState = &guardResource{}
)

func NewGuardResource() resource.Resource { return &guardResource{} }

type guardResource struct{ client *client.Client }

type guardModel struct {
	ID          types.String         `tfsdk:"id"`
	Slug        types.String         `tfsdk:"slug"`
	Name        types.String         `tfsdk:"name"`
	Description types.String         `tfsdk:"description"`
	Checks      jsontypes.Normalized `tfsdk:"checks"`
	Threshold   types.Float64        `tfsdk:"threshold"`
	Action      types.String         `tfsdk:"action"`
	Message     types.String         `tfsdk:"message"`
	Status      types.String         `tfsdk:"status"`
	Scope       types.String         `tfsdk:"scope"`
}

func (r *guardResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_guard"
}

func (r *guardResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A guard: checks run on tool calls and responses that redact, warn or block when their combined certainty reaches the threshold. " +
			"An attribute left out is not managed: the guard keeps its current value.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required:   true,
				Validators: []validator.String{slugValidator()},
			},
			"name":        schema.StringAttribute{Required: true},
			"description": keptString("Description; set \"\" to clear it."),
			"checks": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Required:   true,
				Description: "JSON array of checks: { id, name, type = builtin | regex | jsonata | llm, certainty, config, disabled }. " +
					"See the Guards API reference for each type's config. A setting Willow returns that the configuration leaves out, " +
					"such as a check disabled or an ignore_pattern added in the dashboard, shows as a change. " +
					"On a built-in guard, the first apply that writes checks stops Willow's catalog updates to them: " +
					"a new or updated default check then reaches the guard only through this list.",
			},
			"threshold": schema.Float64Attribute{
				Optional: true, Computed: true,
				Description:   "Combined certainty at which the guard acts. A new guard defaults to 5." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.Float64{float64planmodifier.UseStateForUnknown()},
			},
			"action": schema.StringAttribute{
				Optional: true, Computed: true,
				Description: "redact, warn, warn_user or block. A new guard defaults to block." + keptWhenLeftOut,
				Validators:  []validator.String{stringvalidator.OneOf("redact", "warn", "warn_user", "block")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					defaultOnCreate("block"),
				},
			},
			"message": keptString("Message shown when the guard acts; set \"\" to clear it."),
			"status": schema.StringAttribute{
				Optional: true, Computed: true,
				Description: "active or draft. A new guard defaults to active." + keptWhenLeftOut,
				Validators:  []validator.String{stringvalidator.OneOf("active", "draft")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					defaultOnCreate("active"),
				},
			},
			"scope": schema.StringAttribute{
				Optional: true, Computed: true,
				Description: "runtime (tool calls, prompts, agents) or buildtime (code and skill scans). " +
					"A new guard defaults to runtime." + keptWhenLeftOut,
				Validators: []validator.String{stringvalidator.OneOf("buildtime", "runtime")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					defaultOnCreate("runtime"),
				},
			},
		},
	}
}

func (r *guardResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

// toInput returns the write for m: with a prior state, only what changed.
func (r *guardResource) toInput(m guardModel, prior *guardModel) client.GuardInput {
	was := guardModel{}
	if prior != nil {
		was = *prior
	}
	send := func(plan, state attr.Value) bool { return isKnown(plan) && (prior == nil || !plan.Equal(state)) }
	var in client.GuardInput
	if send(m.Name, was.Name) {
		in.Name = m.Name.ValueString()
	}
	if send(m.Slug, was.Slug) {
		in.Slug = m.Slug.ValueString()
	}
	if send(m.Description, was.Description) {
		in.Description = stringPtr(m.Description)
	}
	if send(m.Checks, was.Checks) {
		in.Checks = rawJSON(m.Checks)
	}
	if send(m.Threshold, was.Threshold) {
		v := m.Threshold.ValueFloat64()
		in.Threshold = &v
	}
	if send(m.Action, was.Action) {
		in.Action = m.Action.ValueString()
	}
	if send(m.Message, was.Message) {
		in.Message = stringPtr(m.Message)
	}
	if send(m.Status, was.Status) {
		in.Status = m.Status.ValueString()
	}
	if send(m.Scope, was.Scope) {
		in.Scope = stringPtr(m.Scope)
	}
	return in
}

func (r *guardResource) apply(g *client.Guard, m *guardModel) {
	m.ID = types.StringValue(g.ID)
	m.Slug = types.StringValue(g.Slug)
	m.Name = keepTrimmed(m.Name, &g.Name)
	description := ""
	if g.Description != nil {
		description = *g.Description
	}
	m.Description = keepTrimmed(m.Description, &description)
	if m.Checks.IsNull() || m.Checks.IsUnknown() {
		m.Checks = compactJSON(g.Checks)
	} else {
		m.Checks = syncJSONStrict(m.Checks, g.Checks, guardCheckServerFields)
	}
	m.Threshold = types.Float64Value(float64(g.Threshold))
	m.Action = types.StringValue(g.Action)
	if g.Message == nil && isKnown(m.Message) && m.Message.ValueString() == "" {
		// Clearing writes "", which Willow may store as null.
	} else {
		m.Message = stringOrNull(g.Message)
	}
	m.Status = types.StringValue(g.Status)
	m.Scope = stringOrNull(g.Scope)
}

func (r *guardResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan guardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateGuard(ctx, r.toInput(plan, nil))
	if err != nil {
		resp.Diagnostics.AddError("Creating guard failed", err.Error())
		return
	}
	guard, err := r.client.GetGuard(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError("Reading created guard failed", err.Error())
		return
	}
	r.apply(guard, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *guardResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state guardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	guard, err := r.client.GetGuard(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading guard failed", err.Error())
		return
	}
	r.apply(guard, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *guardResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state guardModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := r.toInput(plan, &state)
	id := state.ID.ValueString()
	if err := r.client.UpdateGuard(ctx, id, in); err != nil {
		resp.Diagnostics.AddError("Updating guard failed", err.Error())
		return
	}
	guard, err := r.client.GetGuard(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated guard failed", err.Error())
		return
	}
	r.apply(guard, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *guardResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state guardModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	err := r.client.DeleteGuard(ctx, id)
	if err == nil || client.IsNotFound(err) {
		return
	}
	// Willow answers 400 for a guard that is already gone.
	if _, getErr := r.client.GetGuard(ctx, id); client.IsNotFound(getErr) {
		return
	}
	resp.Diagnostics.AddError("Deleting guard failed", err.Error())
}

// guardCheckServerFields are the check fields Willow derives itself.
var guardCheckServerFields = map[string]bool{"modified": true, "is_custom": true}

// ImportState accepts a guard ID or slug.
func (r *guardResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var guard *client.Guard
	var err error
	if uuidPattern.MatchString(req.ID) {
		guard, err = r.client.GetGuard(ctx, req.ID)
	} else {
		guard, err = r.client.GetGuardBySlug(ctx, req.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Importing guard failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), guard.ID)...)
}
