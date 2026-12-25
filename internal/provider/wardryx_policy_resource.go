package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &wardryxPolicyResource{}
	_ resource.ResourceWithConfigure   = &wardryxPolicyResource{}
	_ resource.ResourceWithImportState = &wardryxPolicyResource{}
)

// emptyStringList is every list attribute's Computed Default, and what
// recordToModel returns when Wardryx's response omits the list (an empty list,
// not null) -- these must always agree, or Terraform sees a plan/apply
// mismatch. See Schema's own comment for why.
var emptyStringList = types.ListValueMust(types.StringType, []attr.Value{})

// wardryxPolicyResource implements taipan_wardryx_policy: one Wardryx
// admin-managed policy document, set via PUT /v1/policies/{id} and read
// back via GET /v1/policies/{id} (wardryx's internal/api). This is layered
// on top of Wardryx's own -policy/WARDRYX_POLICY file-loaded rules, which
// this resource never touches or sees: those stay a permanent floor no API
// write can remove (see wardryx's own README, "Policy-as-code"). Unlike
// taipan_budget, Wardryx's policy API has a real DELETE endpoint, so
// destroying this resource actually removes the rule from Wardryx, not
// just from Terraform state.
type wardryxPolicyResource struct {
	client *WardryxClient
}

// NewWardryxPolicyResource is a resource.Resource constructor for the
// provider's Resources() list.
func NewWardryxPolicyResource() resource.Resource {
	return &wardryxPolicyResource{}
}

// wardryxPolicyResourceModel maps taipan_wardryx_policy's schema to/from
// Terraform state.
type wardryxPolicyResourceModel struct {
	ID                    types.String     `tfsdk:"id"`
	Name                  types.String     `tfsdk:"name"`
	Target                types.String     `tfsdk:"target"`
	Org                   types.String     `tfsdk:"org"`
	DenyTool              types.List       `tfsdk:"deny_tool"`
	AllowTool             types.List       `tfsdk:"allow_tool"`
	AllowModels           types.List       `tfsdk:"allow_models"`
	AllowDomains          types.List       `tfsdk:"allow_domains"`
	RequireHumanAboveUSD  types.Float64    `tfsdk:"require_human_above_usd"`
	DenyAboveUSD          types.Float64    `tfsdk:"deny_above_usd"`
	MaxSteps              types.Int64      `tfsdk:"max_steps"`
	DenyIfUnattested      types.Bool       `tfsdk:"deny_if_unattested"`
	RequireIdentitySource types.List       `tfsdk:"require_identity_source"`
	DenyIfChainUnproven   types.Bool       `tfsdk:"deny_if_chain_unproven"`
	MaxChainDepth         types.Int64      `tfsdk:"max_chain_depth"`
	RequireRootPrincipal  types.String     `tfsdk:"require_root_principal"`
	HoldIfSignal          *signalRuleModel `tfsdk:"hold_if_signal"`
	GrantTool             types.List       `tfsdk:"grant_tool"`
	UpdatedAt             types.String     `tfsdk:"updated_at"`
}

// signalRuleModel is the hold_if_signal attribute; nil is null.
type signalRuleModel struct {
	Name           types.String  `tfsdk:"name"`
	Values         types.List    `tfsdk:"values"`
	MinProbability types.Float64 `tfsdk:"min_probability"`
	WhenAbsent     types.String  `tfsdk:"when_absent"`
}

// optionalList, optionalString, optionalInt and optionalBool are the fields
// whose zero value means "no constraint" in Wardryx, the same as absent.
func optionalList(description string) schema.ListAttribute {
	return schema.ListAttribute{
		ElementType: types.StringType,
		Optional:    true,
		Computed:    true,
		Default:     listdefault.StaticValue(emptyStringList),
		Description: description,
	}
}

func optionalString(description string) schema.StringAttribute {
	return schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""), Description: description}
}

func optionalInt(description string) schema.Int64Attribute {
	return schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0), Description: description}
}

func optionalBool(description string) schema.BoolAttribute {
	return schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), Description: description}
}

func (r *wardryxPolicyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_wardryx_policy"
}

func (r *wardryxPolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages one Wardryx admin policy-as-code document (PUT/GET/DELETE /v1/policies/{id}), layered on top of Wardryx's own -policy/WARDRYX_POLICY file-loaded rules, which this resource never touches -- those stay a permanent floor no API write can remove. " +
			"A write replaces the whole stored policy. Creating over a policy that already exists goes ahead only if it is identical (otherwise import it), an update is refused when the policy was written since the plan, and a stored field this provider version does not know is reported at plan and refused at apply. " +
			"Rename a resource with a moved block and do not set create_before_destroy on it: a create of an identical policy adopts it, and destroying the old address then deletes it. " +
			"The full set of attributes needs Wardryx 2.6.0 or later, a threshold of 0 needs 1.1.1; 2.10.1 or later is recommended. " +
			"when_no_grant and require_preview are set in Wardryx's policy file only, so they are not attributes here. " +
			"Requires the provider's wardryx_key to be an admin-role Wardryx bearer key; a non-admin key fails with a 403 diagnostic from the Wardryx API.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Required:    true,
				Description: "The policy id, e.g. ops-guard. Wardryx addresses policies by this id, not by name -- there is no rename, only PUT-by-id and DELETE-by-id, so changing it forces a new resource.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			// Wardryx's PUT replaces the whole policy, so every field it
			// accepts is an attribute here. Most also set Computed and a
			// Default equal to their zero value, which in wardryx means "no
			// constraint", the same as absent: the response omits it either
			// way, and without the Default Terraform would plan null and read
			// a zero. The two thresholds and hold_if_signal are Optional only,
			// because there null and zero are different rules.
			"name": optionalString("Human-readable policy name, used in Wardryx's Reason strings and logs. Wardryx uses target when it is empty."),
			"target": schema.StringAttribute{
				Required:    true,
				Description: "The agent:// glob this policy applies to (\"*\" matches any run of characters including \"/\"; \"?\" matches exactly one character).",
			},
			"org": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description: "The organisation whose decisions this policy governs; empty means every organisation. Left unset, the stored value is kept, and a change made to it outside Terraform is kept too without a diff: set it, including org = \"\", to have Terraform hold it. " +
					"An admin key in a multi-org Wardryx writes its own org only: Wardryx stamps that org on a policy written without one, and org = \"\" with such a key fails with \"inconsistent result\". Only a cross-org admin key can write an empty or another org.",
			},
			"deny_tool":     optionalList("Tool names this policy refuses outright."),
			"allow_tool":    optionalList("The closed list of tools the matched agents may use. Empty or unset means no restriction, not \"no tool\"."),
			"allow_models":  optionalList("The models the matched agents may use, as ids or globs. Empty or unset means no restriction."),
			"allow_domains": optionalList("Network destinations a matched agent's declared tools may reach. Only restricts domains a DecideRequest actually declares; see Wardryx's own README for the exact semantics."),
			"require_human_above_usd": schema.Float64Attribute{
				Optional:    true,
				Description: "Estimated cost above which a human must approve the action (a hold, not a deny). Unset means no threshold; 0 holds every priced call.",
			},
			"deny_above_usd": schema.Float64Attribute{
				Optional:    true,
				Description: "Hard cost ceiling that no approval_token lifts. Unset means no ceiling; 0 denies every priced call.",
			},
			"max_steps":               optionalInt("Caps how many steps a run may take. 0 or unset means no cap."),
			"deny_if_unattested":      optionalBool("Denies any request from an agent with no live attestation (attestation method \"\" or \"none\")."),
			"require_identity_source": optionalList("Identity sources a request must come with: agent-token, client-key, none. Empty or unset means no requirement."),
			"deny_if_chain_unproven":  optionalBool("Denies a request whose delegation chain is present and was not proved."),
			"max_chain_depth":         optionalInt("Caps the entries of a delegation chain. 0 or unset means no policy cap."),
			"require_root_principal":  optionalString("Glob the root of the delegation chain must match; a request with no chain is then denied. Empty means no requirement."),
			"hold_if_signal": schema.SingleNestedAttribute{
				Optional:    true,
				Description: "Holds a request that carries a matching typed signal. A signal can only hold, never deny. Unset means no rule.",
				Attributes: map[string]schema.Attribute{
					"name":   schema.StringAttribute{Required: true, Description: "The signal this rule reads, e.g. action.risk_class."},
					"values": schema.ListAttribute{ElementType: types.StringType, Required: true, Description: "The signal values that hold."},
					"min_probability": schema.Float64Attribute{
						Required:    true,
						Description: "Lowest probability that holds, from 0 to 1. 0 holds on any probability.",
					},
					"when_absent": schema.StringAttribute{
						Optional:    true,
						Description: "What to do with a tool call that carries no such signal: allow (the default) or hold.",
					},
				},
			},
			"grant_tool": optionalList("Tools this policy grants to the matched agents, lifting a when_no_grant floor set in Wardryx's policy file; \"*\" grants every tool. The target must name one trust domain."),
			"updated_at": schema.StringAttribute{
				Computed:    true,
				Description: "RFC 3339 timestamp of this policy's last write, as reported by Wardryx.",
			},
		},
	}
}

func (r *wardryxPolicyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	clients, ok := req.ProviderData.(*providerClients)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected taipan_wardryx_policy Configure type",
			fmt.Sprintf("Expected *provider.providerClients, got: %T. Report this issue to the provider maintainers.", req.ProviderData),
		)
		return
	}
	if clients.Wardryx == nil {
		resp.Diagnostics.AddError(
			"Missing Wardryx configuration",
			"taipan_wardryx_policy requires wardryx_url and wardryx_key, set in the provider block or via the WARDRYX_URL/WARDRYX_KEY environment variables.",
		)
		return
	}
	r.client = clients.Wardryx
}

func (r *wardryxPolicyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.applyPolicy(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics)
}

func (r *wardryxPolicyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior wardryxPolicyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.applyPolicy(ctx, req.Plan, &prior, &resp.State, &resp.Diagnostics)
}

// applyPolicy backs both Create and Update: Wardryx's PUT /v1/policies/{id}
// is upsert (create-or-replace), so both operations converge on the same
// check-then-PUT-then-store-response logic. prior is nil on Create.
func (r *wardryxPolicyResource) applyPolicy(ctx context.Context, plan tfsdk.Plan, prior *wardryxPolicyResourceModel, state *tfsdk.State, diags *diag.Diagnostics) {
	var data wardryxPolicyResourceModel
	diags.Append(plan.Get(ctx, &data)...)
	if diags.HasError() {
		return
	}

	doc, d := modelToDocument(ctx, data)
	diags.Append(d...)
	if diags.HasError() {
		return
	}

	if !r.safeToReplace(ctx, data.ID.ValueString(), doc, prior, diags) {
		return
	}

	result, err := r.client.PutPolicy(ctx, data.ID.ValueString(), doc)
	if err != nil {
		diags.AddError("Error setting taipan_wardryx_policy", err.Error())
		return
	}

	// State is derived from Wardryx's own response, not just echoed from
	// plan: org may be stamped server-side and updated_at is server-assigned,
	// so round-tripping the response keeps state and Wardryx in agreement
	// (mirrors budgetResource.applyBudget for limit_usd).
	newData, d := recordToModel(ctx, *result)
	diags.Append(d...)
	if diags.HasError() {
		return
	}

	diags.Append(state.Set(ctx, &newData)...)
}

// fieldsAddedIn030 are the policy fields state written by 0.2.x never held.
var fieldsAddedIn030 = []string{
	"org", "allow_tool", "allow_models", "require_identity_source", "deny_if_chain_unproven",
	"max_chain_depth", "require_root_principal", "hold_if_signal", "grant_tool",
}

// differingFields names every policy field on which the stored policy and the
// document disagree, in either direction. A field absent on one side and
// present on the other differs: absent is "no threshold" or "every org" in
// Wardryx, not the value the other side holds.
func differingFields(stored, sent map[string]any) []string {
	names := map[string]bool{}
	for name := range stored {
		names[name] = true
	}
	for name := range sent {
		names[name] = true
	}
	delete(names, "id")
	delete(names, "updated_at")
	var out []string
	for name := range names {
		if !reflect.DeepEqual(stored[name], sent[name]) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// fileOnlyFields are set in Wardryx's policy file and refused by its PUT, so no
// provider version will manage them.
var fileOnlyFields = []string{"deny_if_signal", "require_preview", "when_no_grant"}

// unknownAdvice says what to do about stored fields the provider cannot manage.
func unknownAdvice(names []string) string {
	for _, name := range names {
		if !slices.Contains(fileOnlyFields, name) {
			return "Upgrade the provider, or manage this policy outside Terraform."
		}
	}
	return "These are set in Wardryx's policy file only, so no provider version manages them: move the rule to the policy file, or remove it from the stored policy."
}

// safeToReplace reads the stored policy before a PUT replaces it, and refuses a
// write that would change something the plan did not show. It only refuses, it
// never merges.
//
// On every write: no stored field this provider does not manage. On create,
// which no refresh preceded: the stored policy must equal the document. On
// update: the stored policy must still exist and be the one the plan was made
// from, by updated_at, and state written by an earlier version must not meet a field it
// never held. updated_at has second granularity, and nothing locks Wardryx
// between this GET and the PUT.
func (r *wardryxPolicyResource) safeToReplace(ctx context.Context, id string, doc WardryxPolicyDocument, prior *wardryxPolicyResourceModel, diags *diag.Diagnostics) bool {
	stored, err := r.client.GetPolicy(ctx, id)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			if prior == nil {
				return true
			}
			diags.AddError("taipan_wardryx_policy changed since the plan",
				fmt.Sprintf("Wardryx's policy %q: policy was deleted since the plan; run a new plan. Nothing was written.", id))
			return false
		}
		diags.AddError("Error setting taipan_wardryx_policy", "reading the stored policy before replacing it: "+err.Error())
		return false
	}
	if len(stored.Unknown) > 0 {
		diags.AddError("taipan_wardryx_policy would erase fields it does not know",
			fmt.Sprintf("Wardryx's policy %q holds %s, which this provider version does not manage. A write replaces the whole policy, so nothing was written. %s",
				id, strings.Join(stored.Unknown, ", "), unknownAdvice(stored.Unknown)))
		return false
	}

	if prior != nil {
		if !prior.UpdatedAt.IsNull() && prior.UpdatedAt.ValueString() != stored.UpdatedAt {
			diags.AddError("taipan_wardryx_policy changed since the plan",
				fmt.Sprintf("Wardryx's policy %q was written after Terraform last read it (updated_at %q, state holds %q). Nothing was written. Run a new plan with refresh and review it.",
					id, stored.UpdatedAt, prior.UpdatedAt.ValueString()))
			return false
		}
		// A list 0.3.0 has read is never null.
		if prior.AllowTool.IsNull() {
			var unseen []string
			for _, name := range fieldsAddedIn030 {
				if _, ok := stored.Stored[name]; ok {
					unseen = append(unseen, name)
				}
			}
			if len(unseen) > 0 {
				diags.AddError("taipan_wardryx_policy was not refreshed since the upgrade",
					fmt.Sprintf("Wardryx's policy %q holds %s, which state written by an earlier provider version never held. Nothing was written. Run a new plan with refresh and review it.",
						id, strings.Join(unseen, ", ")))
				return false
			}
		}
		return true
	}

	body, err := json.Marshal(doc)
	var sent map[string]any
	if err == nil {
		err = json.Unmarshal(body, &sent)
	}
	if err != nil {
		diags.AddError("Error setting taipan_wardryx_policy", "encode policy document: "+err.Error())
		return false
	}
	differ := differingFields(stored.Stored, sent)
	if len(differ) == 0 {
		return true
	}
	hint := ""
	if doc.Org == "" && stored.Org != "" {
		hint = fmt.Sprintf(" Wardryx stamps an org admin key's org on a policy: if that is how it got there, set org = %q in the configuration.", stored.Org)
	}
	diags.AddError("taipan_wardryx_policy already exists",
		fmt.Sprintf("Wardryx's policy %q already exists and differs from this configuration in %s. Creating over it would change it unseen, so nothing was written. Run `terraform import` for this id, then plan and review.%s",
			id, strings.Join(differ, ", "), hint))
	return false
}

func (r *wardryxPolicyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data wardryxPolicyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	result, err := r.client.GetPolicy(ctx, data.ID.ValueString())
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			// The policy no longer exists in Wardryx (deleted out of band,
			// or never landed server-side): drop it from state so
			// Terraform plans a recreate instead of reporting a false "no
			// changes", mirroring budgetResource.Read's same handling of a
			// run missing from ListBudgets.
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading taipan_wardryx_policy", err.Error())
		return
	}

	if len(result.Unknown) > 0 {
		resp.Diagnostics.AddWarning("Wardryx holds policy fields this provider does not know",
			fmt.Sprintf("Policy %q holds %s. The plan cannot show them, and an apply that changes this policy is refused. %s", result.ID, strings.Join(result.Unknown, ", "), unknownAdvice(result.Unknown)))
	}

	newData, d := recordToModel(ctx, *result)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newData)...)
}

func (r *wardryxPolicyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data wardryxPolicyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Unlike taipan_budget (no server-side delete, state-only removal),
	// Wardryx's policy API has a real DELETE -- call it. A 404 (already
	// gone, e.g. deleted out of band) is not an error here: the end state
	// Delete is meant to reach ("this id is not enforced by Wardryx") is
	// already true.
	if err := r.client.DeletePolicy(ctx, data.ID.ValueString()); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return
		}
		resp.Diagnostics.AddError("Error deleting taipan_wardryx_policy", err.Error())
	}
}

func (r *wardryxPolicyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// modelToDocument converts Terraform state/plan into the wire document
// PutPolicy sends. A null threshold stays nil and is not sent; a zero is sent.
func modelToDocument(ctx context.Context, data wardryxPolicyResourceModel) (WardryxPolicyDocument, diag.Diagnostics) {
	var diags diag.Diagnostics
	doc := WardryxPolicyDocument{
		Name:                 data.Name.ValueString(),
		Target:               data.Target.ValueString(),
		Org:                  data.Org.ValueString(),
		RequireHumanAboveUSD: data.RequireHumanAboveUSD.ValueFloat64Pointer(),
		DenyAboveUSD:         data.DenyAboveUSD.ValueFloat64Pointer(),
		MaxSteps:             data.MaxSteps.ValueInt64(),
		DenyIfUnattested:     data.DenyIfUnattested.ValueBool(),
		DenyIfChainUnproven:  data.DenyIfChainUnproven.ValueBool(),
		MaxChainDepth:        data.MaxChainDepth.ValueInt64(),
		RequireRootPrincipal: data.RequireRootPrincipal.ValueString(),
	}

	list := func(l types.List, into *[]string) {
		if !l.IsNull() && !l.IsUnknown() {
			diags.Append(l.ElementsAs(ctx, into, false)...)
		}
	}
	list(data.DenyTool, &doc.DenyTool)
	list(data.AllowTool, &doc.AllowTool)
	list(data.AllowModels, &doc.AllowModels)
	list(data.AllowDomains, &doc.AllowDomains)
	list(data.RequireIdentitySource, &doc.RequireIdentitySource)
	list(data.GrantTool, &doc.GrantTool)

	if h := data.HoldIfSignal; h != nil {
		doc.HoldIfSignal = &WardryxSignalRule{
			Name:           h.Name.ValueString(),
			Values:         []string{},
			MinProbability: h.MinProbability.ValueFloat64Pointer(),
			WhenAbsent:     h.WhenAbsent.ValueStringPointer(),
		}
		list(h.Values, &doc.HoldIfSignal.Values)
	}
	return doc, diags
}

// recordToModel converts a WardryxPolicyRecord (PutPolicy/GetPolicy's
// response) into Terraform state. A field with a Computed Default resolves to
// that zero value when Wardryx omits it; a threshold or hold_if_signal that
// Wardryx does not hold stays null.
func recordToModel(ctx context.Context, rec WardryxPolicyRecord) (wardryxPolicyResourceModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	list := func(ss []string) types.List {
		l, d := stringListOrEmpty(ctx, ss)
		diags.Append(d...)
		return l
	}
	data := wardryxPolicyResourceModel{
		ID:                    types.StringValue(rec.ID),
		Name:                  types.StringValue(rec.Name),
		Target:                types.StringValue(rec.Target),
		Org:                   types.StringValue(rec.Org),
		DenyTool:              list(rec.DenyTool),
		AllowTool:             list(rec.AllowTool),
		AllowModels:           list(rec.AllowModels),
		AllowDomains:          list(rec.AllowDomains),
		RequireHumanAboveUSD:  types.Float64PointerValue(rec.RequireHumanAboveUSD),
		DenyAboveUSD:          types.Float64PointerValue(rec.DenyAboveUSD),
		MaxSteps:              types.Int64Value(rec.MaxSteps),
		DenyIfUnattested:      types.BoolValue(rec.DenyIfUnattested),
		RequireIdentitySource: list(rec.RequireIdentitySource),
		DenyIfChainUnproven:   types.BoolValue(rec.DenyIfChainUnproven),
		MaxChainDepth:         types.Int64Value(rec.MaxChainDepth),
		RequireRootPrincipal:  types.StringValue(rec.RequireRootPrincipal),
		GrantTool:             list(rec.GrantTool),
		UpdatedAt:             types.StringValue(rec.UpdatedAt),
	}
	if h := rec.HoldIfSignal; h != nil {
		data.HoldIfSignal = &signalRuleModel{
			Name:           types.StringValue(h.Name),
			Values:         list(h.Values),
			MinProbability: types.Float64PointerValue(h.MinProbability),
			WhenAbsent:     types.StringPointerValue(h.WhenAbsent),
		}
	}
	return data, diags
}

// stringListOrEmpty mirrors the lists' own Computed Default: emptyStringList,
// not a null List.
func stringListOrEmpty(ctx context.Context, ss []string) (types.List, diag.Diagnostics) {
	if len(ss) == 0 {
		return emptyStringList, nil
	}
	return types.ListValueFrom(ctx, types.StringType, ss)
}
