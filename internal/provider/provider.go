// Package provider implements the Paradime Terraform provider.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

const (
	envEndpoint     = "PARADIME_API_ENDPOINT"
	envAPIKey       = "PARADIME_API_KEY"
	envAPISecret    = "PARADIME_API_SECRET"
	envWorkspaceUID = "PARADIME_WORKSPACE_UID"
)

var (
	_ provider.Provider            = (*paradimeProvider)(nil)
	_ provider.ProviderWithActions = (*paradimeProvider)(nil)
)

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &paradimeProvider{version: version}
	}
}

type paradimeProvider struct {
	version string
}

type providerModel struct {
	APIEndpoint         types.String `tfsdk:"api_endpoint"`
	APIKey              types.String `tfsdk:"api_key"`
	APISecret           types.String `tfsdk:"api_secret"`
	WorkspaceUID        types.String `tfsdk:"workspace_uid"`
	MaxRateLimitRetries types.Int64  `tfsdk:"max_rate_limit_retries"`
}

func (p *paradimeProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "paradime"
	resp.Version = p.version
}

func (p *paradimeProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage Paradime through the Paradime Admin and Bolt APIs: workspaces, " +
			"environments, warehouse connections, git, users, API keys, alerts, " +
			"integrations, budgets, Bolt schedules and DinoAI agents. The Admin API is available on the " +
			"Enterprise plan.\n\n" +
			"Generate API credentials in the Paradime workspace or account settings; see " +
			"[API keys](https://docs.paradime.io/developers/api-keys). A bearer token " +
			"(`prdm_wsp_...` for one workspace, `prdm_cmp_...` for a company) goes in `api_secret` and " +
			"needs no `api_key`. A legacy key and secret pair needs both.",
		Attributes: map[string]schema.Attribute{
			"api_endpoint": schema.StringAttribute{
				MarkdownDescription: "The Paradime API endpoint, as shown with your API credentials. Defaults to `" + envEndpoint + "`.",
				Optional:            true,
			},
			"api_key": schema.StringAttribute{
				MarkdownDescription: "The legacy API key. Not needed with a bearer token. Defaults to `" + envAPIKey + "`.",
				Optional:            true,
				Sensitive:           true,
			},
			"api_secret": schema.StringAttribute{
				MarkdownDescription: "A bearer token (`prdm_wsp_...` or `prdm_cmp_...`), or the legacy API secret. Defaults to `" + envAPISecret + "`.",
				Optional:            true,
				Sensitive:           true,
			},
			"workspace_uid": schema.StringAttribute{
				MarkdownDescription: "The workspace a company token (`prdm_cmp_...`) manages. Resources can override it. Defaults to `" + envWorkspaceUID + "`.",
				Optional:            true,
			},
			"max_rate_limit_retries": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("How many times to retry a request the API refuses for its rate limit, after the wait the API asks for. Defaults to %d.", client.DefaultMaxRateLimitRetries),
				Optional:            true,
			},
		},
	}
}

func (p *paradimeProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for name, value := range map[string]types.String{
		"api_endpoint":  cfg.APIEndpoint,
		"api_key":       cfg.APIKey,
		"api_secret":    cfg.APISecret,
		"workspace_uid": cfg.WorkspaceUID,
	} {
		if value.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown Paradime provider setting",
				fmt.Sprintf("%s is not known until apply. Set it to a value known at plan time, or use its environment variable.", name))
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	endpoint := valueOrEnv(cfg.APIEndpoint, envEndpoint)
	secret := valueOrEnv(cfg.APISecret, envAPISecret)
	if endpoint == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_endpoint"), "Missing Paradime API endpoint",
			"Set api_endpoint in the provider configuration or the "+envEndpoint+" environment variable.")
	}
	if secret == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_secret"), "Missing Paradime API secret",
			"Set api_secret in the provider configuration or the "+envAPISecret+" environment variable.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	clientCfg := client.Config{
		Endpoint:     endpoint,
		APIKey:       valueOrEnv(cfg.APIKey, envAPIKey),
		APISecret:    secret,
		WorkspaceUID: valueOrEnv(cfg.WorkspaceUID, envWorkspaceUID),
		UserAgent:    fmt.Sprintf("terraform-provider-paradime/%s (+https://registry.terraform.io/providers/paradime-io/paradime) terraform/%s", p.version, req.TerraformVersion),
	}
	if !cfg.MaxRateLimitRetries.IsNull() && !cfg.MaxRateLimitRetries.IsUnknown() {
		retries := int(cfg.MaxRateLimitRetries.ValueInt64())
		clientCfg.MaxRateLimitRetries = &retries
	}
	c, err := client.New(clientCfg)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Paradime provider configuration", err.Error())
		return
	}
	resp.DataSourceData = c
	resp.ResourceData = c
	resp.ActionData = c
}

func (p *paradimeProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewEnvironmentResource,
		NewWorkspaceResource,
		NewWarehouseConnectionResource,
		NewEnvironmentVariableResource,
		NewAlertNotificationsResource,
		NewIntegrationResource,
		NewConsumptionBudgetResource,
		NewBoltScheduleResource,
		NewBoltTriggerURLResource,
		NewGitDeployKeyResource,
		NewGitRepositoryResource,
		NewUserResource,
		NewAutoJoinDomainsResource,
		NewCompanyAPIKeyResource,
		NewWorkspaceAPIKeyResource,
		NewDinoAIAgentResource,
		NewDinoAIAgentGraphResource,
		NewDinoAISettingsResource,
	}
}

func (p *paradimeProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewWorkspaceDataSource,
		NewEnvironmentDataSource,
		NewEnvironmentsDataSource,
		NewEnvironmentVariablesDataSource,
		NewBoltSchedulesDataSource,
		NewSetupStatusDataSource,
		NewUsersDataSource,
	}
}

// Actions need Terraform 1.14 or later.
func (p *paradimeProvider) Actions(_ context.Context) []func() action.Action {
	return []func() action.Action{
		NewDeployBoltSchedulesAction,
	}
}

func valueOrEnv(value types.String, env string) string {
	if !value.IsNull() {
		return value.ValueString()
	}
	return os.Getenv(env)
}
