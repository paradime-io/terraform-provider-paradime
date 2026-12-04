package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/paradime-io/terraform-provider-paradime/internal/client"
)

var (
	_ resource.Resource                = (*companyAPIKeyResource)(nil)
	_ resource.ResourceWithConfigure   = (*companyAPIKeyResource)(nil)
	_ resource.ResourceWithImportState = (*companyAPIKeyResource)(nil)
)

var apiKeyID = regexp.MustCompile(`^[0-9]+$`)

// NewCompanyAPIKeyResource builds the paradime_company_api_key resource.
func NewCompanyAPIKeyResource() resource.Resource {
	return &companyAPIKeyResource{}
}

type companyAPIKeyResource struct {
	client *client.Client
}

type companyAPIKeyModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	CapabilityGroups types.Set    `tfsdk:"capability_groups"`
	WorkspaceUIDs    types.Set    `tfsdk:"workspace_uids"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
	Token            types.String `tfsdk:"token"`
	Capabilities     types.List   `tfsdk:"capabilities"`
	CreatedAt        types.String `tfsdk:"created_at"`
}

// apiKeyDescription is what both API key resources say about keys.
const apiKeyDescription = "Paradime shows a key's token once, when it is created: the resource keeps it in the Terraform " +
	"state, as the sensitive `token`, and an imported key has none. Protect the state accordingly. A key gets no more " +
	"than the key Terraform uses: only capability groups that key holds, and no later expiry; Paradime refuses " +
	"anything more. Paradime can't change a key: changing its name, groups or expiry replaces it, which revokes the " +
	"old key and creates a new one with a new token. Names are unique among working keys: to rotate a key with " +
	"`create_before_destroy`, change its name too. Destroying the resource revokes the key at once. A key revoked or " +
	"expired outside Terraform is planned to be created again."

// apiKeyAttributes are the attributes both API key resources have.
func apiKeyAttributes(groups []string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "The key's id.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"name": schema.StringAttribute{
			MarkdownDescription: "The key's name, unique among the working keys. Changing it replaces the key.",
			Required:            true,
			Validators:          []validator.String{stringvalidator.RegexMatches(trimmedName, "must not be blank or start or end with whitespace")},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
		"capability_groups": schema.SetAttribute{
			MarkdownDescription: "What the key may do: one or more of `" + strings.Join(groups, "`, `") + "`. " +
				"Each must be one the key Terraform uses holds, and on the company's plan. Paradime reports a key's " +
				"`capabilities`, not its groups: an imported key takes the configured groups without a change. " +
				"Changing them replaces the key.",
			Required:      true,
			ElementType:   types.StringType,
			Validators:    []validator.Set{setvalidator.SizeAtLeast(1), setvalidator.ValueStringsAre(stringvalidator.OneOf(groups...))},
			PlanModifiers: []planmodifier.Set{setplanmodifier.RequiresReplaceIf(changedGroups, "Changing the groups replaces the key, except right after an import.", "Changing the groups replaces the key, except right after an import.")},
		},
		"expires_at": schema.StringAttribute{
			MarkdownDescription: "When the key stops working, in RFC 3339 form such as `2027-01-31T00:00:00Z`. It must be in the future, and no later than the expiry of the key " +
				"Terraform uses, if that expires. Left out, the key never expires, which Paradime refuses when the key " +
				"Terraform uses expires. Changing it replaces the key.",
			Optional:      true,
			Validators:    []validator.String{rfc3339{}},
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(otherInstant, "Changing the time replaces the key; writing the same time another way doesn't.", "Changing the time replaces the key; writing the same time another way doesn't.")},
		},
		"token": schema.StringAttribute{
			MarkdownDescription: "The key's bearer token. Paradime shows it only when the key is created; null for an imported key.",
			Computed:            true,
			Sensitive:           true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"capabilities": schema.ListAttribute{
			MarkdownDescription: "What the key may do, by capability, such as `users:admin:read`, sorted.",
			Computed:            true,
			ElementType:         types.StringType,
			PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
		},
		"created_at": schema.StringAttribute{
			MarkdownDescription: "When the key was created, in UTC.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
}

func (r *companyAPIKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_company_api_key"
}

func (r *companyAPIKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := apiKeyAttributes(client.CapabilityGroups)
	attributes["workspace_uids"] = schema.SetAttribute{
		MarkdownDescription: "The uids of the workspaces the key can reach: each one the key Terraform uses can reach. Changing them replaces the key.",
		Required:            true,
		ElementType:         types.StringType,
		Validators:          []validator.Set{setvalidator.SizeAtLeast(1), setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
		PlanModifiers:       []planmodifier.Set{setplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A company API key (`prdm_cmp_...`): a key that reaches several workspaces. Needs a company " +
			"token with the API keys admin capabilities (`MANAGE_API_KEYS`).\n\n" + apiKeyDescription,
		Attributes: attributes,
	}
}

func (r *companyAPIKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *companyAPIKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan companyAPIKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	input, diags := apiKeyInput(ctx, plan.Name, plan.CapabilityGroups, plan.ExpiresAt)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(plan.WorkspaceUIDs.ElementsAs(ctx, &input.WorkspaceUIDs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	sort.Strings(input.WorkspaceUIDs)
	key, token, err := r.client.CreateCompanyAPIKey(ctx, input)
	if client.HasCode(err, client.CodeConflict) {
		hint := "To manage it, import it (`terraform import <address> <id>`): its token can't be read back. Or revoke it, or give this key another name."
		if keys, listErr := r.client.ListCompanyAPIKeys(ctx); listErr == nil {
			for _, k := range keys {
				if k.Name != nil && *k.Name == input.Name {
					hint = fmt.Sprintf("To manage it, import it (`terraform import <address> %s`): its token can't be read back. Or revoke it, or give this key another name.", k.ID)
				}
			}
		}
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Could not create the company API key", fmt.Sprintf("%s\n\n%s", err, hint))
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "Could not create the company API key", err)
		return
	}
	plan.Token = types.StringValue(token)
	resp.Diagnostics.Append(plan.fromAPI(ctx, key)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *companyAPIKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state companyAPIKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetCompanyAPIKey(ctx, state.ID.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "Could not read the company API key", err)
		return
	}
	if key == nil || key.RevokedAt != nil || expired(key.ExpiresAt) {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, key)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records the capability groups of an imported key, and its expiry written
// another way: any other change replaces it.
func (r *companyAPIKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state companyAPIKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.CapabilityGroups, state.ExpiresAt = plan.CapabilityGroups, plan.ExpiresAt
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *companyAPIKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state companyAPIKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.RevokeCompanyAPIKey(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "Could not revoke the company API key", err)
	}
}

// ImportState takes the key's id.
func (r *companyAPIKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !apiKeyID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected the key's id, a number, got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m *companyAPIKeyModel) fromAPI(ctx context.Context, k *client.CompanyAPIKey) (diags diag.Diagnostics) {
	m.ID = types.StringValue(k.ID)
	m.Name = stringPtrValue(k.Name)
	m.ExpiresAt = apiTime(m.ExpiresAt, k.ExpiresAt)
	m.CreatedAt = apiTime(types.StringNull(), k.CreatedAt)
	var d diag.Diagnostics
	m.Capabilities, d = types.ListValueFrom(ctx, types.StringType, nonNil(k.Capabilities))
	diags.Append(d...)
	m.WorkspaceUIDs, d = types.SetValueFrom(ctx, types.StringType, k.WorkspaceUIDs())
	diags.Append(d...)
	if m.Token.IsUnknown() {
		m.Token = types.StringNull()
	}
	return diags
}

// apiKeyInput reads the settings both kinds of key share.
func apiKeyInput(ctx context.Context, name types.String, groups types.Set, expiresAt types.String) (client.APIKeyInput, diag.Diagnostics) {
	input := client.APIKeyInput{Name: name.ValueString()}
	diags := groups.ElementsAs(ctx, &input.CapabilityGroups, false)
	sort.Strings(input.CapabilityGroups)
	if isSet(expiresAt) {
		t, err := time.Parse(time.RFC3339, expiresAt.ValueString())
		if err != nil {
			diags.AddAttributeError(path.Root("expires_at"), "Invalid expires_at", err.Error())
		}
		input.ExpiresAt = &t
	}
	return input, diags
}

// apiTime is the time the API returned, as an RFC 3339 time in UTC; or current, when that is
// the same instant written another way, so the configured form stays.
func apiTime(current types.String, value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	t, err := client.ParseTime(*value)
	if err != nil {
		return types.StringValue(*value)
	}
	if isSet(current) {
		if c, err := time.Parse(time.RFC3339, current.ValueString()); err == nil && c.Truncate(time.Second).Equal(t.Truncate(time.Second)) {
			return current
		}
	}
	return types.StringValue(t.UTC().Truncate(time.Second).Format(time.RFC3339))
}

// expired reports whether a key's expiry, as the API wrote it, has passed.
func expired(value *string) bool {
	if value == nil {
		return false
	}
	t, err := client.ParseTime(*value)
	return err == nil && !t.After(time.Now())
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// changedGroups replaces a key whose groups change, except right after an import, when the
// state has none: Paradime doesn't report a key's groups.
func changedGroups(_ context.Context, req planmodifier.SetRequest, resp *setplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = !req.StateValue.IsNull()
}

// otherInstant replaces a key whose expiry changes, unless the new value is the same instant
// written another way, as after an import, which reads it in UTC.
func otherInstant(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = true
	if !isSet(req.StateValue) || !isSet(req.PlanValue) {
		return
	}
	a, errA := time.Parse(time.RFC3339, req.StateValue.ValueString())
	b, errB := time.Parse(time.RFC3339, req.PlanValue.ValueString())
	resp.RequiresReplace = errA != nil || errB != nil || !a.Truncate(time.Second).Equal(b.Truncate(time.Second))
}

// rfc3339 checks a time is in RFC 3339 form.
type rfc3339 struct{}

func (rfc3339) Description(context.Context) string {
	return "must be an RFC 3339 time such as 2027-01-31T00:00:00Z"
}

func (v rfc3339) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v rfc3339) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := time.Parse(time.RFC3339, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid time", fmt.Sprintf("%q %s.", req.ConfigValue.ValueString(), v.Description(ctx)))
	}
}
