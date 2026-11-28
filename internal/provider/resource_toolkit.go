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
		Description: "An org-level toolkit: a curated set of tools from one or more MCP servers, plus optional prompts and resources.",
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
			"status": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("active"),
				Description: "active (published) or draft. Defaults to active.",
				Validators:  []validator.String{stringvalidator.OneOf("active", "draft")},
			},
			"tools": schema.StringAttribute{
				CustomType: jsontypes.NormalizedType{},
				Required:   true,
				Description: "JSON object from MCP server ID to \"all\" or a list of tool names, for example " +
					"jsonencode({ (willow_mcp_server.github.id) = [\"create_issue\"], (willow_mcp_server.jira.id) = \"all\" }).",
			},
			"prompts": schema.StringAttribute{
				CustomType:  jsontypes.NormalizedType{},
				Optional:    true,
				Description: "JSON array of prompts ({ name, slug, description, outputContent, arguments }).",
			},
			"resources": schema.StringAttribute{
				CustomType:  jsontypes.NormalizedType{},
				Optional:    true,
				Description: "JSON array of resources ({ name, slug, description, outputContent }).",
			},
		},
	}
}

func (r *toolkitResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromResource(req, resp)
}

func (r *toolkitResource) toInput(m toolkitModel) client.ToolkitInput {
	desc := m.Description.ValueString()
	in := client.ToolkitInput{
		Name:             m.Name.ValueString(),
		Slug:             m.Slug.ValueString(),
		Description:      &desc,
		Status:           m.Status.ValueString(),
		IntegrationTools: rawJSON(m.Tools),
		Prompts:          rawJSON(m.Prompts),
		Resources:        rawJSON(m.Resources),
	}
	// Explicit empty lists clear anything set outside Terraform.
	if in.Prompts == nil {
		in.Prompts = []byte("[]")
	}
	if in.Resources == nil {
		in.Resources = []byte("[]")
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
	if current.IsNull() {
		if string(remote) == "[]" || string(remote) == "null" {
			return current
		}
		return compactJSON(remote)
	}
	return syncJSON(current, remote)
}

func (r *toolkitResource) apply(t *client.Toolkit, m *toolkitModel) {
	m.ID = types.StringValue(t.ID)
	m.Slug = types.StringValue(t.Slug)
	m.Name = types.StringValue(t.Name)
	m.Description = types.StringValue(t.Description)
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
	in := r.toInput(plan)
	created, err := r.client.CreateToolkit(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Creating toolkit failed", err.Error())
		return
	}
	// Willow creates toolkits as drafts; publishing is a second call.
	if plan.Status.ValueString() != "draft" {
		if err := r.client.UpdateToolkit(ctx, created.Slug, client.ToolkitInput{Status: plan.Status.ValueString()}); err != nil {
			resp.Diagnostics.AddError("Publishing toolkit failed", err.Error())
			// Keep the draft in state so the next apply publishes it.
			r.apply(created, &plan)
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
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
	in := r.toInput(plan)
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
