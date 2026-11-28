package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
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
		Description: "A guard: checks run on tool calls and responses that redact, warn or block when their combined certainty reaches the threshold.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required:   true,
				Validators: []validator.String{slugValidator()},
			},
			"name": schema.StringAttribute{Required: true},
			"description": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString(""),
			},
			"checks": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Required:   true,
				Description: "JSON array of checks: { id, name, type = builtin | regex | jsonata | llm, certainty, config, disabled }. " +
					"See the Guards API reference for each type's config.",
			},
			"threshold": schema.Float64Attribute{
				Optional: true, Computed: true, Default: float64default.StaticFloat64(5),
				Description: "Combined certainty at which the guard acts. Defaults to 5.",
			},
			"action": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("block"),
				Validators: []validator.String{stringvalidator.OneOf("redact", "warn", "warn_user", "block")},
			},
			"message": schema.StringAttribute{Optional: true, Description: "Message shown when the guard acts."},
			"status": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("active"),
				Description: "active or draft. Defaults to active.",
				Validators:  []validator.String{stringvalidator.OneOf("active", "draft")},
			},
			"scope": schema.StringAttribute{
				Optional:   true,
				Validators: []validator.String{stringvalidator.OneOf("buildtime", "runtime")},
			},
		},
	}
}

func (r *guardResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *guardResource) toInput(m guardModel) client.GuardInput {
	desc := m.Description.ValueString()
	threshold := m.Threshold.ValueFloat64()
	return client.GuardInput{
		Name:        m.Name.ValueString(),
		Slug:        m.Slug.ValueString(),
		Description: &desc,
		Checks:      rawJSON(m.Checks),
		Threshold:   &threshold,
		Action:      m.Action.ValueString(),
		Message:     stringPtr(m.Message),
		Status:      m.Status.ValueString(),
		Scope:       stringPtr(m.Scope),
	}
}

func (r *guardResource) apply(g *client.Guard, m *guardModel) {
	m.ID = types.StringValue(g.ID)
	m.Slug = types.StringValue(g.Slug)
	m.Name = types.StringValue(g.Name)
	if g.Description != nil {
		m.Description = types.StringValue(*g.Description)
	} else {
		m.Description = types.StringValue("")
	}
	if m.Checks.IsNull() || m.Checks.IsUnknown() {
		m.Checks = compactJSON(g.Checks)
	} else {
		m.Checks = syncJSON(m.Checks, g.Checks)
	}
	m.Threshold = types.Float64Value(float64(g.Threshold))
	m.Action = types.StringValue(g.Action)
	if g.Message != nil && *g.Message != "" || !m.Message.IsNull() {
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
	created, err := r.client.CreateGuard(ctx, r.toInput(plan))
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
	in := r.toInput(plan)
	// A message removed from config is cleared, not left as it was.
	if in.Message == nil && !state.Message.IsNull() {
		empty := ""
		in.Message = &empty
	}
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
	if err := r.client.DeleteGuard(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting guard failed", err.Error())
	}
}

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
