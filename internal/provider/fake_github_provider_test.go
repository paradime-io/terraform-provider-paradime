package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// fakeGitHubProvider stands in for the GitHub provider (integrations/github) in tests: its
// github_repository_deploy_key adds a deploy key to the fake's remote
// git@github.com:<owner>/<repository>.git, as the real one adds it on GitHub. Only the
// attributes the examples use.
type fakeGitHubProvider struct{ api *fakeAPI }

// gitHubFactories serves the Paradime provider and the GitHub stand-in.
func gitHubFactories(api *fakeAPI) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"paradime": providerserver.NewProtocol6WithError(New("test")()),
		"github":   providerserver.NewProtocol6WithError(&fakeGitHubProvider{api: api}),
	}
}

type fakeGitHubConfig struct {
	api   *fakeAPI
	owner string
}

func (p *fakeGitHubProvider) Metadata(_ context.Context, _ fwprovider.MetadataRequest, resp *fwprovider.MetadataResponse) {
	resp.TypeName = "github"
}

func (p *fakeGitHubProvider) Schema(_ context.Context, _ fwprovider.SchemaRequest, resp *fwprovider.SchemaResponse) {
	resp.Schema = pschema.Schema{Attributes: map[string]pschema.Attribute{"owner": pschema.StringAttribute{Optional: true}}}
}

func (p *fakeGitHubProvider) Configure(ctx context.Context, req fwprovider.ConfigureRequest, resp *fwprovider.ConfigureResponse) {
	var owner types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("owner"), &owner)...)
	resp.ResourceData = &fakeGitHubConfig{api: p.api, owner: owner.ValueString()}
}

func (p *fakeGitHubProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return &fakeDeployKeyResource{} }}
}

func (p *fakeGitHubProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }

type fakeDeployKeyResource struct{ cfg *fakeGitHubConfig }

type fakeDeployKeyModel struct {
	ID         types.String `tfsdk:"id"`
	Title      types.String `tfsdk:"title"`
	Repository types.String `tfsdk:"repository"`
	Key        types.String `tfsdk:"key"`
	ReadOnly   types.Bool   `tfsdk:"read_only"`
}

func (r *fakeDeployKeyResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "github_repository_deploy_key"
}

func (r *fakeDeployKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{
		"id":         schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"title":      schema.StringAttribute{Required: true, PlanModifiers: replace},
		"repository": schema.StringAttribute{Required: true, PlanModifiers: replace},
		"key":        schema.StringAttribute{Required: true, PlanModifiers: replace},
		"read_only": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
			PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()}},
	}}
}

func (r *fakeDeployKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.cfg = req.ProviderData.(*fakeGitHubConfig)
	}
}

func (r *fakeDeployKeyResource) uri(m *fakeDeployKeyModel) string {
	return fmt.Sprintf("git@github.com:%s/%s.git", r.cfg.owner, m.Repository.ValueString())
}

func (r *fakeDeployKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m fakeDeployKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	uri := r.uri(&m)
	var found bool
	r.cfg.api.do(func() {
		if remote := r.cfg.api.gitHost().Remotes[uri]; remote != nil {
			remote.Keys[m.Key.ValueString()] = !m.ReadOnly.ValueBool()
			found = true
		}
	})
	if !found {
		resp.Diagnostics.AddError("Not Found", "GET https://api.github.com/repos/"+uri+": 404 Not Found")
		return
	}
	m.ID = types.StringValue(m.Repository.ValueString() + ":" + m.Title.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *fakeDeployKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m fakeDeployKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	var present bool
	r.cfg.api.do(func() {
		present = r.cfg.api.gitHost().Remotes[r.uri(&m)].hasKey(m.Key.ValueString())
	})
	if !present {
		resp.State.RemoveResource(ctx)
	}
}

func (r *fakeDeployKeyResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {
}

func (r *fakeDeployKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m fakeDeployKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	r.cfg.api.do(func() {
		if remote := r.cfg.api.gitHost().Remotes[r.uri(&m)]; remote != nil {
			delete(remote.Keys, m.Key.ValueString())
		}
	})
}
