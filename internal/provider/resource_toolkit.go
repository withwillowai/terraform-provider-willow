package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

var (
	_ resource.Resource                = &toolkitResource{}
	_ resource.ResourceWithConfigure   = &toolkitResource{}
	_ resource.ResourceWithImportState = &toolkitResource{}
)

func NewToolkitResource() resource.Resource { return &toolkitResource{} }

type toolkitResource struct{ client *client.Client }

type toolkitModel struct {
	ID          types.String         `tfsdk:"id"`
	Slug        types.String         `tfsdk:"slug"`
	Name        types.String         `tfsdk:"name"`
	Description types.String         `tfsdk:"description"`
	Status      types.String         `tfsdk:"status"`
	Tools       jsontypes.Normalized `tfsdk:"tools"`
	Prompts     jsontypes.Normalized `tfsdk:"prompts"`
	Resources   jsontypes.Normalized `tfsdk:"resources"`
}

func (r *toolkitResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_toolkit"
}

func (r *toolkitResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An org-level toolkit: a curated set of tools from one or more MCP servers, plus optional prompts and resources. " +
			"An attribute left out is not managed: the toolkit keeps its current value.",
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
			"status": schema.StringAttribute{
				Optional: true, Computed: true,
				Description: "active (published) or draft. A new toolkit is a draft unless this says active." + keptWhenLeftOut,
				Validators:  []validator.String{stringvalidator.OneOf("active", "draft")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					defaultOnCreate("draft"),
				},
			},
			"tools": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Required:   true,
				Description: "JSON object from MCP server ID to \"all\" or a list of tool names, for example " +
					"jsonencode({ (willow_mcp_server.github.id) = [\"create_issue\"], (willow_mcp_server.jira.id) = \"all\" }).",
			},
			"prompts": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Optional:   true,
				Computed:   true,
				Description: "JSON array of prompts ({ name, slug, description, outputContent, arguments }); " +
					"set jsonencode([]) to remove them." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"resources": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Optional:   true,
				Computed:   true,
				Description: "JSON array of resources ({ name, slug, description, outputContent }); " +
					"set jsonencode([]) to remove them." + keptWhenLeftOut,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *toolkitResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

// toInput returns the write for m: with a prior state, only what changed.
func (r *toolkitResource) toInput(m toolkitModel, prior *toolkitModel) client.ToolkitInput {
	was := toolkitModel{}
	if prior != nil {
		was = *prior
	}
	send := func(plan, state attr.Value) bool { return isKnown(plan) && (prior == nil || !plan.Equal(state)) }
	var in client.ToolkitInput
	if send(m.Name, was.Name) {
		in.Name = m.Name.ValueString()
	}
	if send(m.Slug, was.Slug) {
		in.Slug = m.Slug.ValueString()
	}
	if send(m.Description, was.Description) {
		in.Description = stringPtr(m.Description)
	}
	if send(m.Status, was.Status) {
		in.Status = m.Status.ValueString()
	}
	if send(m.Tools, was.Tools) {
		in.IntegrationTools = rawJSON(m.Tools)
	}
	if send(m.Prompts, was.Prompts) {
		in.Prompts = rawJSON(m.Prompts)
	}
	if send(m.Resources, was.Resources) {
		in.Resources = rawJSON(m.Resources)
	}
	return in
}

func itemsOf(wrapper *struct {
	Items json.RawMessage `json:"items"`
}) json.RawMessage {
	if wrapper == nil || len(wrapper.Items) == 0 {
		return []byte("[]")
	}
	return wrapper.Items
}

func syncOptionalList(current jsontypes.Normalized, remote json.RawMessage) jsontypes.Normalized {
	if !isKnown(current) {
		if string(remote) == "[]" || string(remote) == "null" {
			return jsontypes.NewNormalizedNull()
		}
		return compactJSON(remote)
	}
	if string(remote) == "[]" || string(remote) == "null" {
		var items []any
		if json.Unmarshal([]byte(current.ValueString()), &items) == nil && len(items) == 0 {
			return current
		}
	}
	return syncJSON(current, remote)
}

func (r *toolkitResource) apply(t *client.Toolkit, m *toolkitModel) {
	m.ID = types.StringValue(t.ID)
	m.Slug = types.StringValue(t.Slug)
	m.Name = keepTrimmed(m.Name, &t.Name)
	m.Description = keepTrimmed(m.Description, &t.Description)
	m.Status = types.StringValue(t.Status)
	if m.Tools.IsNull() || m.Tools.IsUnknown() {
		m.Tools = compactJSON(t.IntegrationTools)
	} else {
		m.Tools = syncJSON(m.Tools, t.IntegrationTools)
	}
	m.Prompts = syncOptionalList(m.Prompts, itemsOf(t.Prompts))
	m.Resources = syncOptionalList(m.Resources, itemsOf(t.Resources))
}

func (r *toolkitResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan toolkitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := r.toInput(plan, nil)
	created, err := r.client.CreateToolkit(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating toolkit failed", err.Error())
		return
	}
	// Willow creates toolkits as drafts; publishing is a second call.
	if plan.Status.ValueString() != "draft" {
		if err := r.client.UpdateToolkit(ctx, created.Slug, client.ToolkitInput{Status: plan.Status.ValueString()}); err != nil {
			// A failed create is replaced on the next apply, so take the
			// draft back and let that apply create it again.
			if delErr := r.client.DeleteToolkit(ctx, created.Slug); delErr != nil && !client.IsNotFound(delErr) {
				resp.Diagnostics.AddError("Publishing toolkit failed",
					fmt.Sprintf("%s. Removing the unpublished draft failed too (%s); the next apply replaces it.", err, delErr))
				r.apply(created, &plan)
				resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
				return
			}
			resp.Diagnostics.AddError("Publishing toolkit failed",
				fmt.Sprintf("%s. The new toolkit was removed, so the next apply creates it again.", err))
			return
		}
	}
	toolkit, err := r.client.GetToolkit(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError("Reading created toolkit failed", err.Error())
		return
	}
	r.apply(toolkit, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *toolkitResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state toolkitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	toolkit, err := r.client.GetToolkit(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading toolkit failed", err.Error())
		return
	}
	r.apply(toolkit, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *toolkitResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state toolkitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetToolkit(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Reading toolkit before update failed", err.Error())
		return
	}
	in := r.toInput(plan, &state)
	// Changing status needs the publish permission; don't ask for it otherwise.
	if in.Status == current.Status {
		in.Status = ""
	}
	if err := r.client.UpdateToolkit(ctx, current.Slug, in); err != nil {
		resp.Diagnostics.AddError("Updating toolkit failed", err.Error())
		return
	}
	toolkit, err := r.client.GetToolkit(ctx, current.ID)
	if err != nil {
		resp.Diagnostics.AddError("Reading updated toolkit failed", err.Error())
		return
	}
	r.apply(toolkit, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *toolkitResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state toolkitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetToolkit(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading toolkit before delete failed", err.Error())
		return
	}
	if err := r.client.DeleteToolkit(ctx, current.Slug); err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting toolkit failed", err.Error())
	}
}

// ImportState accepts a toolkit ID or slug.
func (r *toolkitResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var toolkit *client.Toolkit
	var err error
	if uuidPattern.MatchString(req.ID) {
		toolkit, err = r.client.GetToolkit(ctx, req.ID)
	} else {
		toolkit, err = r.client.GetToolkitBySlug(ctx, req.ID)
	}
	if err != nil {
		resp.Diagnostics.AddError("Importing toolkit failed", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), toolkit.ID)...)
}
