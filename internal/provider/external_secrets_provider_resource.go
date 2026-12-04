package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                     = (*externalSecretsProviderResource)(nil)
	_ resource.ResourceWithConfigure        = (*externalSecretsProviderResource)(nil)
	_ resource.ResourceWithImportState      = (*externalSecretsProviderResource)(nil)
	_ resource.ResourceWithConfigValidators = (*externalSecretsProviderResource)(nil)
)

// The secret managers and their fields, as ExternalSecretsProviderConfigInput and the
// *Settings types of the Admin API (gql/admin_api/external_secrets.py in the backend).

type secretsProviderField struct {
	// name is the Terraform attribute; gql the input field, and the settings field when the
	// API returns it.
	name, gql   string
	required    bool
	description string
	// secret fields are write-only: settings return only has, whether one is saved.
	secret bool
	has    string
	// hint is the settings field holding the value's last characters, for a value the API
	// doesn't return.
	hint string
	json bool
}

type secretsProviderSpec struct {
	// name is the Terraform attribute and the input field; apiName the provider's name.
	name, apiName string
	description   string
	fields        []secretsProviderField
}

const credentialNote = " Write-only in Paradime: Terraform keeps the value you set, and shows a change only when Paradime reports none saved. " +
	"Left out, Paradime keeps the saved one, unless the credentials now belong to another account. It can't be an external-secret reference."

var secretsProviderSpecs = []secretsProviderSpec{
	{
		name: "aws", apiName: client.SecretsProviderAWS,
		description: "AWS Secrets Manager: an IAM user's access key, which Paradime uses to assume `role_arn`.",
		fields: []secretsProviderField{
			{name: "access_key_id", gql: "accessKeyId", required: true, hint: "accessKeyIdHint",
				description: "The IAM access key id. Paradime returns only its last 4 characters: Terraform sees a change made outside Terraform only when those differ."},
			{name: "secret_access_key", gql: "secretAccessKey", secret: true, has: "hasSecretAccessKey",
				description: "The IAM secret access key." + credentialNote},
			{name: "role_arn", gql: "roleArn", required: true, description: "The ARN of the role that can read the secrets."},
			{name: "region", gql: "region", required: true, description: "The AWS region of the secrets, such as `eu-west-1`."},
		},
	},
	{
		name: "azure", apiName: client.SecretsProviderAzure,
		description: "Azure Key Vault: a service principal that can read the vault's secrets.",
		fields: []secretsProviderField{
			{name: "tenant_id", gql: "tenantId", required: true, description: "The Microsoft Entra tenant id."},
			{name: "client_id", gql: "clientId", required: true, description: "The service principal's client id."},
			{name: "client_secret", gql: "clientSecret", secret: true, has: "hasClientSecret",
				description: "The service principal's client secret." + credentialNote},
			{name: "default_vault_url", gql: "defaultVaultUrl", description: "The vault references use when they name none, such as `https://acme.vault.azure.net`."},
		},
	},
	{
		name: "gcp", apiName: client.SecretsProviderGCP,
		description: "GCP Secret Manager: a service account that can read the project's secrets.",
		fields: []secretsProviderField{
			{name: "service_account_json", gql: "serviceAccountJson", secret: true, has: "hasServiceAccountJson", json: true,
				description: "The service account key, as JSON." + credentialNote},
			{name: "default_project", gql: "defaultProject", description: "The project references use when they name none."},
		},
	},
}

func secretsProviderSpecFor(apiName string) *secretsProviderSpec {
	for i := range secretsProviderSpecs {
		if secretsProviderSpecs[i].apiName == apiName {
			return &secretsProviderSpecs[i]
		}
	}
	return nil
}

func secretsProviderAttrTypes(spec secretsProviderSpec) map[string]attr.Type {
	t := map[string]attr.Type{}
	for _, f := range spec.fields {
		t[f.name] = types.StringType
	}
	return t
}

// settingsValue reads a settings field by its GraphQL name.
func settingsValue(s *client.ExternalSecretsProviderSettings, gql string) any {
	if s == nil {
		return nil
	}
	switch gql {
	case "accessKeyIdHint":
		return s.AccessKeyIDHint
	case "roleArn":
		return s.RoleARN
	case "region":
		return s.Region
	case "hasSecretAccessKey":
		return s.HasSecretAccessKey
	case "tenantId":
		return s.TenantID
	case "clientId":
		return s.ClientID
	case "defaultVaultUrl":
		return s.DefaultVaultURL
	case "hasClientSecret":
		return s.HasClientSecret
	case "defaultProject":
		return s.DefaultProject
	case "hasServiceAccountJson":
		return s.HasServiceAccountJSON
	}
	return nil
}

// NewExternalSecretsProviderResource builds the paradime_external_secrets_provider resource.
func NewExternalSecretsProviderResource() resource.Resource {
	return &externalSecretsProviderResource{}
}

type externalSecretsProviderResource struct {
	client *client.Client
}

type externalSecretsProviderModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceUID    types.String `tfsdk:"workspace_uid"`
	TestReference   types.String `tfsdk:"test_reference"`
	LastValidatedAt types.String `tfsdk:"last_validated_at"`
	AWS             types.Object `tfsdk:"aws"`
	Azure           types.Object `tfsdk:"azure"`
	GCP             types.Object `tfsdk:"gcp"`
}

func (m *externalSecretsProviderModel) providers() map[string]*types.Object {
	return map[string]*types.Object{"aws": &m.AWS, "azure": &m.Azure, "gcp": &m.GCP}
}

// selected returns the spec and the value of the provider m sets; nil when none is known.
func (m *externalSecretsProviderModel) selected() (*secretsProviderSpec, types.Object) {
	providers := m.providers()
	for i, spec := range secretsProviderSpecs {
		if obj := *providers[spec.name]; !obj.IsNull() && !obj.IsUnknown() {
			return &secretsProviderSpecs[i], obj
		}
	}
	return nil, types.Object{}
}

func (r *externalSecretsProviderResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_external_secrets_provider"
}

func (r *externalSecretsProviderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "The provider: `AWS`, `AZURE` or `GCP`.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"workspace_uid": schema.StringAttribute{
			MarkdownDescription: "The workspace, for a company token. Defaults to the provider's `workspace_uid`. Changing it replaces the resource.",
			Optional:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"test_reference": schema.StringAttribute{
			MarkdownDescription: "A secret reference of the same provider that Paradime reads with the credentials before it saves them, " +
				"on create and on every change: an AWS Secrets Manager ARN, an Azure Key Vault secret URL or a GCP secret resource name " +
				"(`projects/<project>/secrets/<name>`). A failed read fails the apply with `CONNECTION_TEST_FAILED`, and nothing is saved. " +
				"Left out, Paradime saves the credentials without testing them.",
			Optional:   true,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		},
		"last_validated_at": schema.StringAttribute{
			MarkdownDescription: "When Paradime last read `test_reference` with the saved credentials; null when they were saved without one.",
			Computed:            true,
		},
	}
	for _, spec := range secretsProviderSpecs {
		fields := map[string]schema.Attribute{}
		for _, f := range spec.fields {
			validators := []validator.String{stringvalidator.LengthAtLeast(1)}
			if f.json {
				validators = append(validators, jsonValue{})
			}
			fields[f.name] = schema.StringAttribute{
				MarkdownDescription: f.description,
				Required:            f.required,
				Optional:            !f.required,
				Sensitive:           f.secret,
				Validators:          validators,
			}
		}
		attributes[spec.name] = schema.SingleNestedAttribute{
			MarkdownDescription: spec.description + " Set exactly one provider; changing which replaces the resource.",
			Optional:            true,
			Attributes:          fields,
			PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplaceIf(
				func(_ context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
					resp.RequiresReplace = req.StateValue.IsNull() != req.PlanValue.IsNull()
				},
				"Changing the provider replaces the resource.", "Changing the provider replaces the resource.",
			)},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An external secret manager a Paradime workspace reads secrets from: AWS Secrets Manager, Azure Key Vault " +
			"or GCP Secret Manager. Warehouse connection secrets and environment variable values can then be references to its " +
			"secrets, which Paradime resolves when it uses them. A workspace has at most one of each provider.\n\n" +
			"Needs external secret managers enabled for the account: otherwise Paradime refuses with `PLAN_UPGRADE_REQUIRED`. " +
			"Paradime tests the credentials only with `test_reference`.\n\n" +
			"Credentials are write-only in Paradime: Terraform keeps the values you set, in the state, and can't see a secret " +
			"changed outside Terraform. Terraform refuses to create a provider the workspace already has: import it to manage it. " +
			"Destroying the resource removes the provider, and references to its secrets stop resolving.",
		Attributes: attributes,
	}
}

func (r *externalSecretsProviderResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	paths := make([]path.Expression, 0, len(secretsProviderSpecs))
	for _, spec := range secretsProviderSpecs {
		paths = append(paths, path.MatchRoot(spec.name))
	}
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(paths...)}
}

func (r *externalSecretsProviderResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// input builds the provider input of m, leaving out the secrets m leaves out.
func (m *externalSecretsProviderModel) input() (string, map[string]any) {
	spec, obj := m.selected()
	if spec == nil {
		return "", nil
	}
	settings := map[string]any{}
	values := obj.Attributes()
	for _, f := range spec.fields {
		if v, ok := values[f.name].(types.String); ok && !v.IsNull() && !v.IsUnknown() {
			settings[f.gql] = v.ValueString()
		}
	}
	return spec.apiName, map[string]any{spec.name: settings}
}

func (r *externalSecretsProviderResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan externalSecretsProviderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceUID.ValueString()
	name, input := plan.input()

	// Saving over a provider the workspace has replaces its credentials, and a destroy would
	// then remove it: refuse to take it over.
	existing, err := r.client.GetExternalSecretsProvider(ctx, ws, name)
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the external secret managers", err)
		return
	}
	if existing != nil {
		id := name
		if ws != "" {
			id = ws + "/" + name
		}
		resp.Diagnostics.AddError("External secret manager already exists",
			fmt.Sprintf("The workspace already has a %s secret manager. Import it to manage it: `terraform import <address> %s`, or an `import` block.", name, id))
		return
	}
	saved, err := r.client.SetExternalSecretsProvider(ctx, ws, input, optionalString(plan.TestReference))
	if err != nil {
		apiError(&resp.Diagnostics, "Could not save the external secret manager", err)
		return
	}
	prior := plan
	resp.Diagnostics.Append(plan.fromAPI(saved, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *externalSecretsProviderResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state externalSecretsProviderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	provider, err := r.client.GetExternalSecretsProvider(ctx, state.WorkspaceUID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && provider == nil) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the external secret manager", err)
		return
	}
	prior := state
	resp.Diagnostics.Append(state.fromAPI(provider, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *externalSecretsProviderResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan externalSecretsProviderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, input := plan.input()
	saved, err := r.client.SetExternalSecretsProvider(ctx, plan.WorkspaceUID.ValueString(), input, optionalString(plan.TestReference))
	if err != nil {
		apiError(&resp.Diagnostics, "Could not save the external secret manager", err)
		return
	}
	prior := plan
	resp.Diagnostics.Append(plan.fromAPI(saved, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *externalSecretsProviderResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state externalSecretsProviderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteExternalSecretsProvider(ctx, state.WorkspaceUID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not remove the external secret manager", err)
	}
}

// ImportState takes the provider, `AWS`, `AZURE` or `GCP`, or `<workspace_uid>/<provider>`
// for a company token managing another workspace than the provider's.
func (r *externalSecretsProviderResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ws, name, found := strings.Cut(req.ID, "/")
	if !found {
		ws, name = "", req.ID
	}
	if secretsProviderSpecFor(name) == nil || (found && ws == "") {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected AWS, AZURE or GCP, or <workspace_uid>/<provider>; got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
	if ws != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_uid"), ws)...)
	}
}

// fromAPI copies what the API returned into m. prior is what Terraform holds: the plan after
// a change, the state on a read. Secrets keep prior's values unless the API reports none
// saved; the AWS access key id keeps prior's value while its hint matches, and reads as the
// hint otherwise, so the plan shows a change.
func (m *externalSecretsProviderModel) fromAPI(p *client.ExternalSecretsProvider, prior *externalSecretsProviderModel) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(p.Name)
	m.LastValidatedAt = stringPtrValue(p.LastValidatedAt)
	providers, priorProviders := m.providers(), prior.providers()
	for _, s := range secretsProviderSpecs {
		*providers[s.name] = types.ObjectNull(secretsProviderAttrTypes(s))
	}
	spec := secretsProviderSpecFor(p.Name)
	if spec == nil {
		diags.AddWarning("Unknown secret manager", fmt.Sprintf("Paradime reports a %s secret manager, which this version of the provider doesn't know.", p.Name))
		return diags
	}
	priorValues := map[string]attr.Value{}
	if obj := *priorProviders[spec.name]; !obj.IsNull() && !obj.IsUnknown() {
		priorValues = obj.Attributes()
	}
	priorString := func(name string) types.String {
		if v, ok := priorValues[name].(types.String); ok && !v.IsUnknown() {
			return v
		}
		return types.StringNull()
	}
	values := map[string]attr.Value{}
	for _, f := range spec.fields {
		switch {
		case f.secret:
			stored, _ := settingsValue(p.Settings, f.has).(*bool)
			if boolValue(stored) {
				values[f.name] = priorString(f.name)
			} else {
				values[f.name] = types.StringNull()
			}
		case f.hint != "":
			hint, _ := settingsValue(p.Settings, f.hint).(*string)
			v := priorString(f.name)
			if hint != nil && (v.IsNull() || client.SecretHint(v.ValueString()) != *hint) {
				v = types.StringValue(*hint)
			}
			values[f.name] = v
		default:
			s, _ := settingsValue(p.Settings, f.gql).(*string)
			values[f.name] = stringPtrValue(s)
		}
	}
	obj, d := types.ObjectValue(secretsProviderAttrTypes(*spec), values)
	diags.Append(d...)
	*providers[spec.name] = obj
	return diags
}

// jsonValue refuses a value that is not JSON, without showing the value.
type jsonValue struct{}

func (jsonValue) Description(context.Context) string { return "must be JSON" }

func (v jsonValue) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (jsonValue) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !json.Valid([]byte(req.ConfigValue.ValueString())) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid JSON", "Paradime refuses a service account key that is not JSON.")
	}
}
