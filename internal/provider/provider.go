package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/withwillowai/terraform-provider-willow/internal/client"
)

const defaultHost = "https://app.withwillow.ai"

var _ provider.Provider = &willowProvider{}

type willowProvider struct {
	version string
}

type providerModel struct {
	Host     types.String `tfsdk:"host"`
	APIToken types.String `tfsdk:"api_token"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &willowProvider{version: version}
	}
}

func (p *willowProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "willow"
	resp.Version = p.version
}

func (p *willowProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage a Willow organization as code: MCP servers, groups, toolkits, guards, gateways, background agents, " +
			"admins and admin roles, SSO, the AI provider, log providers and OTLP export. " +
			"MCP servers, groups, toolkits and guards the provider writes are marked as managed by Terraform: the dashboard flags them and Git sync skips them.",
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				Optional: true,
				Description: "URL of the Willow admin dashboard, such as https://app.withwillow.ai (default), " +
					"https://app.eu.withwillow.ai or a self-hosted host. Can also be set with WILLOW_HOST.",
			},
			"api_token": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				Description: "Willow API token (wxt_...) from Admin Settings > API Tokens with the admin:write scope, plus gateway:write for willow_gateway " +
					"and identity:write for willow_admin_user, willow_admin_role and willow_sso. " +
					"Can also be set with WILLOW_API_TOKEN.",
			},
		},
	}
}

func (p *willowProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.Host.IsUnknown() || cfg.APIToken.IsUnknown() {
		resp.Diagnostics.AddError("Unknown provider configuration",
			"host and api_token must be known when the provider is configured.")
		return
	}

	host := firstNonEmpty(cfg.Host.ValueString(), os.Getenv("WILLOW_HOST"), defaultHost)
	token := firstNonEmpty(cfg.APIToken.ValueString(), os.Getenv("WILLOW_API_TOKEN"))
	if token == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_token"), "Missing Willow API token",
			"Set api_token in the provider block or the WILLOW_API_TOKEN environment variable.")
		return
	}

	c, err := client.New(host, token, "terraform-provider-willow/"+p.version)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Willow provider configuration", err.Error())
		return
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *willowProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewMcpServerResource,
		NewGroupResource,
		NewGroupMcpServerResource,
		NewGroupToolkitResource,
		NewPolicyUserResource,
		NewToolkitResource,
		NewGuardResource,
		NewGatewayResource,
		NewBackgroundAgentResource,
		NewAdminUserResource,
		NewAdminRoleResource,
		NewSSOResource,
		NewAIProviderResource,
		NewLogProvidersResource,
		NewOTLPExportResource,
	}
}

func (p *willowProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewMcpServerDataSource,
		NewGroupDataSource,
		NewPolicyDataSource,
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
