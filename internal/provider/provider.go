// Package provider implements the n8n Terraform provider.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

type n8nProvider struct {
	version string
}

type providerModel struct {
	BaseURL            types.String `tfsdk:"base_url"`
	APIKey             types.String `tfsdk:"api_key"`
	InsecureSkipVerify types.Bool   `tfsdk:"insecure_skip_verify"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &n8nProvider{version: version} }
}

func (p *n8nProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "n8n"
	resp.Version = p.version
}

func (p *n8nProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a self-hosted [n8n](https://n8n.io) instance through its public API, " +
			"covering the features that need no paid licence.",
		Attributes: map[string]schema.Attribute{
			"base_url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Address of the n8n instance, such as `https://n8n.example.com`. Defaults to `N8N_BASE_URL`.",
			},
			"api_key": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "n8n API key, created under **Settings > n8n API**. Defaults to `N8N_API_KEY`.",
			},
			"insecure_skip_verify": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Skip TLS certificate checks. Only for instances with a self-signed certificate. Defaults to `false`.",
			},
		},
	}
}

func (p *n8nProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	baseURL := stringSetting(cfg.BaseURL, "base_url", "N8N_BASE_URL", &resp.Diagnostics)
	apiKey := stringSetting(cfg.APIKey, "api_key", "N8N_API_KEY", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := client.New(client.Config{
		BaseURL:            baseURL,
		APIKey:             apiKey,
		UserAgent:          "terraform-provider-n8n/" + p.version,
		InsecureSkipVerify: cfg.InsecureSkipVerify.ValueBool(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Invalid n8n provider configuration", err.Error())
		return
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

func stringSetting(v types.String, attribute, env string, diags *diag.Diagnostics) string {
	if v.IsUnknown() {
		diags.AddAttributeError(path.Root(attribute), "Unknown "+attribute,
			fmt.Sprintf("%s depends on a value that is known only after apply. Set it to a known value or use %s.", attribute, env))
		return ""
	}
	s := v.ValueString()
	if v.IsNull() {
		s = os.Getenv(env)
	}
	if s == "" {
		diags.AddAttributeError(path.Root(attribute), "Missing "+attribute,
			fmt.Sprintf("Set %s in the provider block or the %s environment variable.", attribute, env))
	}
	return s
}

func (p *n8nProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newTagResource,
		newWorkflowResource,
		newCredentialResource,
		newFolderResource,
		newDataTableResource,
		newDataTableRowResource,
		newCommunityPackageResource,
		newUserResource,
		newSkillResource,
		newAIPreferenceResource,
		newRateLimitSettingsResource,
		newOtelSettingsResource,
		newAgentResource,
	}
}

func (p *n8nProvider) DataSources(context.Context) []func() datasource.DataSource {
	var out []func() datasource.DataSource
	for _, d := range allDataSources() {
		out = append(out, func() datasource.DataSource { return &dataSource{definition: d} })
	}
	return out
}

// configureClient returns nil while the provider is not configured yet, which
// happens during validation.
func configureClient(data any, diags *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil
	}
	c, ok := data.(*client.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Got %T. This is a bug in the provider.", data))
	}
	return c
}
