package appplatform

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/grafana/authlib/claims"
	sdkresource "github.com/grafana/grafana-app-sdk/resource"
	apicommon "github.com/grafana/grafana/pkg/apimachinery/apis/common/v0alpha1"
	"github.com/grafana/grafana/pkg/apimachinery/utils"
	"github.com/grafana/terraform-provider-grafana/v5/internal/resources/appplatform/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
)

const (
	errNamespaceMissingIDs = "Expected either Grafana org ID (for local Grafana) or Grafana stack ID (for Grafana Cloud) to be set"

	// DefaultManagerIdentity is the static identity stamped on App Platform resources
	// managed by this Terraform provider. It intentionally excludes version numbers
	// so that upgrading the provider or Terraform does not change the identity
	// (which would be rejected by Grafana as a manager change).
	DefaultManagerIdentity = "grafana-terraform-provider"
)

// ResourceModel is a Terraform model for a Grafana resource.
type ResourceModel struct {
	ID       types.String `tfsdk:"id"`
	Metadata types.Object `tfsdk:"metadata"`
	Spec     types.Object `tfsdk:"spec"`
	Options  types.Object `tfsdk:"options"`
}

// ResourceMetadataModel is a Terraform model for the metadata of a Grafana resource.
type ResourceMetadataModel struct {
	UUID        types.String `tfsdk:"uuid"`
	UID         types.String `tfsdk:"uid"`
	OrgID       types.Int64  `tfsdk:"org_id"`
	FolderUID   types.String `tfsdk:"folder_uid"`
	Version     types.String `tfsdk:"version"`
	URL         types.String `tfsdk:"url"`
	Annotations types.Map    `tfsdk:"annotations"`
}

// metadataAttrTypes is the attribute-type map for the metadata object. It must stay in
// sync with both the metadata block in Schema and the fields of ResourceMetadataModel;
// the Terraform framework requires the struct fields and object attributes to match
// exactly when converting between them.
var metadataAttrTypes = map[string]attr.Type{
	"uuid":        types.StringType,
	"uid":         types.StringType,
	"org_id":      types.Int64Type,
	"folder_uid":  types.StringType,
	"version":     types.StringType,
	"url":         types.StringType,
	"annotations": types.MapType{ElemType: types.StringType},
}

// ResourceConfig is a configuration for a Grafana resource.
type ResourceConfig[T sdkresource.Object] struct {
	Schema       ResourceSpecSchema
	Kind         sdkresource.Kind
	SpecParser   SpecParser[T]
	SpecSaver    SpecSaver[T]
	SecureParser SecureParser[T]
	// MetadataParser and MetadataSaver handle the per-resource attributes declared in
	// Schema.MetadataBlocks. Both are required if (and only if) that map is non-empty.
	MetadataParser MetadataParser[T]
	MetadataSaver  MetadataSaver[T]
	PlanModifier   ResourcePlanModifier
	UpdateDecider  ResourceUpdateDecider
	UseConfigSpec  bool
	// RetryCreateOnConflict retries Create when the API returns a 409 Conflict. Enable it for
	// resources stored in a document shared with other resources under optimistic locking
	// (for example the org's Alertmanager config, which holds template groups, time
	// intervals and routing trees): concurrent creates in one apply can lose the race even
	// though they touch different objects. Update always retries on conflict.
	RetryCreateOnConflict bool
	// WaitForDeletion makes Delete block until the object is actually gone from storage
	// (a subsequent Get returns NotFound) instead of returning as soon as the DELETE call
	// is accepted. App Platform deletes are asynchronous: the DELETE stamps a
	// deletionTimestamp and the object lingers until its finalizers complete. For resources
	// that other resources depend on for referential integrity — notably provisioning
	// repositories, whose parent organization cannot be deleted while the repository still
	// exists — returning early lets Terraform proceed to delete the dependency before the
	// finalizers finish, which fails (e.g. "Failed to delete organization"). Enable this so
	// `terraform destroy` only advances once the resource is truly removed.
	WaitForDeletion bool
}

// ResourceSpecSchema is the Terraform schema for a Grafana resource spec.
type ResourceSpecSchema struct {
	Description         string
	MarkdownDescription string
	DeprecationMessage  string
	SpecAttributes      map[string]schema.Attribute
	SpecBlocks          map[string]schema.Block
	// MetadataBlocks are extra blocks nested inside this resource's `metadata` block, on top
	// of the base attributes every App Platform resource shares. Kubernetes object metadata is
	// only meaningful for some kinds — `ownerReferences` (team-owned folders), for instance, is
	// supported on folders and nowhere else — so these are declared per resource rather than on
	// the shared block, the same way OptionsAttributes works.
	//
	// These are blocks, matching how every other App Platform resource declares nested
	// configuration (the metadata, spec and options blocks themselves).
	MetadataBlocks        map[string]schema.Block
	OptionsAttributes     map[string]schema.Attribute
	SecureValueAttributes map[string]SecureValueAttribute
}

// SecureValueAttribute defines an input in the secure block.
// Values are rendered as write-only Terraform objects with exactly one of:
// - `create` (maps to InlineSecureValue.Create)
// - `name` (maps to InlineSecureValue.Name)
// APIName controls the destination key used in the API object's `.Secure` field.
// When omitted, Terraform attribute name is used as-is.
type SecureValueAttribute struct {
	Description         string
	MarkdownDescription string
	DeprecationMessage  string
	Required            bool
	Optional            bool
	APIName             string
}

// ResourcePlanModifier allows customizing the plan for a resource.
type ResourcePlanModifier func(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse)

// ResourceUpdateDecider allows skipping updates when no server mutation is needed.
type ResourceUpdateDecider func(ctx context.Context, req resource.UpdateRequest, plan ResourceModel, prior ResourceModel) (bool, diag.Diagnostics)

// Resource is a generic Terraform resource for a Grafana resource.
type Resource[T sdkresource.Object, L sdkresource.ListObject] struct {
	config ResourceConfig[T]
	// typedClient is the namespace-agnostic client; namespaced clients are derived from it
	// per operation so that a resource can override the target org via metadata.org_id.
	typedClient *sdkresource.TypedClient[T, L]
	// defaultClient targets the provider-level namespace (from the provider's org_id/stack_id).
	defaultClient *sdkresource.NamespacedClient[T, L]
	// providerStackID is the provider-level Grafana Cloud stack ID (0 for self-hosted). When
	// set, per-resource org_id overrides are rejected because they only apply to self-hosted orgs.
	providerStackID int64
	canOverrideOrg  bool
	clientID        string
	resourceName    string
}

// NamedResource is a Resource with a name and category.
type NamedResource struct {
	Resource resource.Resource
	Name     string
	Category common.ResourceCategory
}

// NewNamedResource creates a new Terraform resource for a Grafana resource.
// The named resource contains the name of the resource and its category.
func NewNamedResource[T sdkresource.Object, L sdkresource.ListObject](
	category common.ResourceCategory, cfg ResourceConfig[T],
) NamedResource {
	return NamedResource{
		Resource: NewResource[T, L](cfg),
		Name:     formatResourceType(cfg.Kind),
		Category: category,
	}
}

// NewResource creates a new Terraform resource for a Grafana resource.
func NewResource[T sdkresource.Object, L sdkresource.ListObject](cfg ResourceConfig[T]) resource.Resource {
	return &Resource[T, L]{
		config:       cfg,
		resourceName: formatResourceType(cfg.Kind),
	}
}

// Metadata returns the metadata for the Resource.
func (r *Resource[T, L]) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.resourceName
}

// Schema returns the schema for the Resource.
func (r *Resource[T, L]) Schema(ctx context.Context, req resource.SchemaRequest, res *resource.SchemaResponse) {
	sch := r.config.Schema

	attrs := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed:    true,
			Description: "The ID of the resource derived from UUID.",
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
	}
	blocks := map[string]schema.Block{
		"metadata": schema.SingleNestedBlock{
			Description: "The metadata of the resource.",
			Attributes:  baseMetadataSchemaAttributes(),
			Blocks:      sch.MetadataBlocks,
		},
		"spec": schema.SingleNestedBlock{
			Description: "The spec of the resource.",
			Attributes:  sch.SpecAttributes,
			Blocks:      sch.SpecBlocks,
		},
		"options": schema.SingleNestedBlock{
			Description: "Options for applying the resource.",
			Attributes:  r.optionsSchemaAttributes(),
		},
	}

	if len(sch.SecureValueAttributes) > 0 {
		if r.config.SecureParser == nil {
			res.Diagnostics.AddError(
				"Invalid resource secure configuration",
				"SecureValueAttributes is configured, but SecureParser is nil.",
			)
		}

		secureAttrs, secureDiags := buildSecureValueSchemaAttributes(sch.SecureValueAttributes)
		res.Diagnostics.Append(secureDiags...)

		blocks["secure"] = schema.SingleNestedBlock{
			Description: "Sensitive credentials. Values are write-only and never stored in Terraform state.",
			Attributes:  secureAttrs,
		}
		attrs["secure_version"] = schema.Int64Attribute{
			Optional:    true,
			Description: "Set this to 1 when using `secure`, then increment it to trigger re-application of secure values.",
		}
	} else if r.config.SecureParser != nil {
		res.Diagnostics.AddError(
			"Invalid resource secure configuration",
			"SecureParser is configured, but SecureValueAttributes is empty.",
		)
	}

	if len(sch.MetadataBlocks) > 0 {
		if r.config.MetadataParser == nil || r.config.MetadataSaver == nil {
			res.Diagnostics.AddError(
				"Invalid resource metadata configuration",
				"MetadataBlocks is configured, but MetadataParser or MetadataSaver is nil.",
			)
		}
	} else if r.config.MetadataParser != nil || r.config.MetadataSaver != nil {
		res.Diagnostics.AddError(
			"Invalid resource metadata configuration",
			"MetadataParser or MetadataSaver is configured, but MetadataBlocks is empty.",
		)
	}

	res.Schema = schema.Schema{
		Description:         sch.Description,
		MarkdownDescription: sch.MarkdownDescription,
		DeprecationMessage:  sch.DeprecationMessage,
		Attributes:          attrs,
		Blocks:              blocks,
	}
}

func (r *Resource[T, L]) ConfigValidators(ctx context.Context) []resource.ConfigValidator {
	if !r.hasSecureSchema() {
		return nil
	}

	return []resource.ConfigValidator{
		secureVersionValidator{},
	}
}

// ModifyPlan customizes the planned values for the resource when configured.
func (r *Resource[T, L]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.config.PlanModifier == nil {
		return
	}

	r.config.PlanModifier(ctx, req, resp)
}

// wasCreatedOrImported reports whether the state comes from Create or from import. Both set
// the ID. A tool that seeds the state from the configuration, like the Crossplane provider,
// does not set it.
func wasCreatedOrImported(data ResourceModel) bool {
	return !data.ID.IsNull() && !data.ID.IsUnknown() && data.ID.ValueString() != ""
}

// Configure initializes the Resource.
func (r *Resource[T, L]) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	// Configure is called multiple times
	// (sometimes when ProviderData is not yet available),
	// we only want to configure once.
	if req.ProviderData == nil {
		return
	}

	// Skip if already configured.
	if r.defaultClient != nil {
		return
	}

	client, ok := req.ProviderData.(*common.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected resource configure type",
			fmt.Sprintf(
				"Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData,
			),
		)

		return
	}

	if client.GrafanaAppPlatformAPI == nil {
		resp.Diagnostics.AddError(
			"Grafana App Platform API client not configured",
			"The grafana provider must be configured with 'url' and 'auth' to use App Platform resources. "+
				"Please check your provider configuration.",
		)
		return
	}

	rcli, err := client.GrafanaAppPlatformAPI.ClientFor(r.config.Kind)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating Grafana App Platform API client",
			err.Error(),
		)

		return
	}

	ns, errMsg := namespaceForClient(client.GrafanaOrgID, client.GrafanaStackID)
	if errMsg != "" {
		resp.Diagnostics.AddError("Error creating Grafana App Platform API client", errMsg)
		return
	}

	r.typedClient = sdkresource.NewTypedClient[T, L](rcli, r.config.Kind)
	r.defaultClient = sdkresource.NewNamespaced(r.typedClient, ns)
	r.providerStackID = client.GrafanaStackID
	r.canOverrideOrg = client.CanOverrideOrg
	r.clientID = client.GrafanaAppPlatformAPIClientID
}

func namespaceForClient(orgID, stackID int64) (string, string) {
	switch {
	// GrafanaOrgID is 1 by default, so we check first if the stack ID is set
	// and only then fall back to org ID, otherwise GrafanaOrgID would always take precedence
	// unless it is explicitly set to 0.
	case stackID > 0:
		return claims.CloudNamespaceFormatter(stackID), ""
	case orgID > 0:
		return claims.OrgNamespaceFormatter(orgID), ""
	default:
		return "", errNamespaceMissingIDs
	}
}

// clientForModel returns the namespaced client to use for the given resource model.
// When metadata.org_id is set it targets that organization's namespace (self-hosted
// Grafana only); otherwise the provider-level default namespace is used.
func (r *Resource[T, L]) clientForModel(data ResourceModel) (*sdkresource.NamespacedClient[T, L], diag.Diagnostics) {
	return r.clientForOrg(orgIDFromMetadata(data.Metadata))
}

// clientForOrg resolves the namespaced client for an explicit per-resource org ID
// override. orgID <= 0 selects the provider-level default client. A non-zero override
// is only valid for self-hosted Grafana (org-<id> namespaces); when the provider is
// configured for a Grafana Cloud stack it is rejected rather than silently ignored.
func (r *Resource[T, L]) clientForOrg(orgID int64) (*sdkresource.NamespacedClient[T, L], diag.Diagnostics) {
	var diags diag.Diagnostics
	if orgID <= 0 {
		return r.defaultClient, diags
	}
	if diags.Append(validateOrgOverride(r.canOverrideOrg, r.providerStackID)...); diags.HasError() {
		return nil, diags
	}
	return sdkresource.NewNamespaced(r.typedClient, claims.OrgNamespaceFormatter(orgID)), diags
}

// validateOrgOverride reports why a per-resource metadata.org_id override is not allowed for
// the current provider auth/target. Overrides only apply to self-hosted Grafana reached with
// basic auth: only basic auth can switch organizations (API keys are org-scoped by construction
// and anonymous auth cannot switch orgs), and Grafana Cloud stacks are addressed by stack_id.
// In every other mode an explicit org_id would silently reach (or fail to reach) an unintended
// namespace.
func validateOrgOverride(canOverrideOrg bool, providerStackID int64) diag.Diagnostics {
	var diags diag.Diagnostics

	if canOverrideOrg {
		return diags
	}

	if providerStackID > 0 {
		diags.AddAttributeError(
			path.Root("metadata").AtName("org_id"),
			"Invalid metadata.org_id",
			"metadata.org_id targets a self-hosted Grafana organization, but the provider is configured for a "+
				"Grafana Cloud stack (stack_id). Remove metadata.org_id, or configure the provider for a self-hosted instance.",
		)
	} else {
		diags.AddAttributeError(
			path.Root("metadata").AtName("org_id"),
			"Invalid metadata.org_id",
			"metadata.org_id is only supported with basic auth. API keys are already org-scoped, and "+
				"anonymous auth cannot switch organizations. Remove metadata.org_id, or authenticate the "+
				"provider with basic auth.",
		)
	}

	return diags
}

// orgIDFromMetadata extracts the optional org_id override from a resource's metadata
// object. It returns 0 when metadata or org_id is absent, null, or unknown.
func orgIDFromMetadata(metadata types.Object) int64 {
	if metadata.IsNull() || metadata.IsUnknown() {
		return 0
	}
	v, ok := metadata.Attributes()["org_id"]
	if !ok {
		return 0
	}
	orgID, ok := v.(types.Int64)
	if !ok || orgID.IsNull() || orgID.IsUnknown() {
		return 0
	}
	return orgID.ValueInt64()
}

// splitImportID parses an App Platform import ID. It accepts either "<uid>" (targeting the
// provider-default org) or "<orgID>:<uid>" (targeting a specific self-hosted organization).
// A non-numeric or non-positive prefix is treated as part of the uid so that uids that
// happen to contain a colon are not misparsed.
func splitImportID(id string) (int64, string) {
	prefix, rest, found := strings.Cut(id, ":")
	if !found {
		return 0, id
	}
	orgID, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil || orgID <= 0 {
		return 0, id
	}
	return orgID, rest
}

// setMetadataOrgID sets metadata.org_id on the model, preserving every other attribute
// (including kind-specific ones) of the metadata object.
func setMetadataOrgID(_ context.Context, data *ResourceModel, orgID int64) diag.Diagnostics {
	attrs := make(map[string]attr.Value, len(data.Metadata.Attributes()))
	for k, v := range data.Metadata.Attributes() {
		attrs[k] = v
	}
	attrs["org_id"] = types.Int64Value(orgID)

	obj, diags := types.ObjectValue(data.Metadata.AttributeTypes(context.Background()), attrs)
	if diags.HasError() {
		return diags
	}
	data.Metadata = obj
	return nil
}

// orgIDValueFromMetadata returns the org_id attribute of a metadata object, or null when absent.
func orgIDValueFromMetadata(metadata types.Object) types.Int64 {
	if metadata.IsNull() || metadata.IsUnknown() {
		return types.Int64Null()
	}
	if v, ok := metadata.Attributes()["org_id"].(types.Int64); ok {
		return v
	}
	return types.Int64Null()
}

// Read reads the Grafana resource.
func (r *Resource[T, L]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	data, diags := getResourceModelFromData(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	secureVersion := types.Int64Null()
	secureConfig := r.nullSecureObject()
	if r.hasSecureSchema() {
		secureConfig, diags = getSecureFromData(ctx, req.State, r.secureAttrTypes())
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		secureVersion, diags = getSecureVersionFromData(ctx, req.State)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	r.readModel(ctx, data, resp, func(updated ResourceModel) {
		resp.Diagnostics.Append(r.setStateWithSecure(ctx, &resp.State, updated, secureConfig, secureVersion)...)
	})
}

func (r *Resource[T, L]) readModel(ctx context.Context, data ResourceModel, resp *resource.ReadResponse, setState func(updated ResourceModel)) {
	obj, ok := r.config.Kind.Schema.ZeroValue().(T)
	if !ok {
		var t T
		resp.Diagnostics.AddError(
			"failed to instantiate resource",
			fmt.Sprintf("invalid type, expected: %T, got: %T", t, r.config.Kind.Schema.ZeroValue()),
		)

		return
	}

	if diag := ParseResourceFromModelWithMetadata(ctx, data, obj, r.config.SpecParser, r.config.MetadataParser); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	var opts ResourceOptions
	if diag := ParseResourceOptionsFromModel(ctx, data, &opts); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	// A state without an ID did not come from Create or from import. Tools that seed the state
	// from the configuration, like the Crossplane provider, create a state without an ID.
	// If Read finds an object that already exists, they never call Create, so options.overwrite
	// has no effect. Reporting the resource as not found makes them call Create. Create finds that
	// the resource exists, and adopts it with overwriteExisting.
	if opts.Overwrite && !wasCreatedOrImported(data) {
		resp.State.RemoveResource(ctx)
		return
	}

	cli, diags := r.clientForModel(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var res T
	err := client.RetryWhile(ctx, client.ReadBackoff, client.IsRetryableServerError, func() error {
		var gerr error
		res, gerr = cli.Get(ctx, obj.GetName())
		return gerr
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.Append(ErrorToDiagnostics(ResourceActionRead, obj.GetName(), r.resourceName, err)...)
		return
	}

	if diag := SaveResourceToModelWithMetadata(ctx, res, &data, r.metadataTypeMap(), r.config.MetadataSaver); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	setState(data)
}

// Create creates a new Grafana resource.
func (r *Resource[T, L]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	data, diags := getResourceModelFromData(ctx, req.Plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	secureVersion := types.Int64Null()
	secureConfig := r.nullSecureObject()
	if r.hasSecureSchema() {
		secureConfig, diags = getSecureFromData(ctx, req.Plan, r.secureAttrTypes())
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		secureVersion, diags = getSecureVersionFromData(ctx, req.Plan)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	r.createModel(ctx, req.Config, data, resp, func(updated ResourceModel) {
		resp.Diagnostics.Append(r.setStateWithSecure(ctx, &resp.State, updated, secureConfig, secureVersion)...)
	})
}

func (r *Resource[T, L]) createModel(
	ctx context.Context,
	cfg tfsdk.Config,
	data ResourceModel,
	resp *resource.CreateResponse,
	setState func(updated ResourceModel),
) {
	parseData := data
	if r.config.UseConfigSpec {
		var config ResourceModel
		if diag := cfg.Get(ctx, &config); diag.HasError() {
			resp.Diagnostics.Append(diag...)
			return
		}
		parseData.Spec = config.Spec
	}
	obj, ok := r.config.Kind.Schema.ZeroValue().(T)
	if !ok {
		var t T
		resp.Diagnostics.AddError(
			"failed to instantiate resource",
			fmt.Sprintf("invalid type, expected: %T, got: %T", t, r.config.Kind.Schema.ZeroValue()),
		)

		return
	}

	if diag := ParseResourceFromModelWithMetadata(ctx, parseData, obj, r.config.SpecParser, r.config.MetadataParser); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	var opts ResourceOptions
	if diag := ParseResourceOptionsFromModel(ctx, data, &opts); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	if err := setManagerProperties(obj, r.managerIdentityFromOptions(data.Options), r.allowUIUpdatesFromOptions(data.Options)); err != nil {
		resp.Diagnostics.AddError("failed to set manager properties", err.Error())
		return
	}

	if diag := r.applySecureValues(ctx, cfg, obj, false); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	cli, diags := r.clientForModel(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var res T
	create := func() error {
		var cerr error
		res, cerr = cli.Create(ctx, obj, sdkresource.CreateOptions{})
		return cerr
	}
	var err error
	if r.config.RetryCreateOnConflict {
		err = client.RetryOnConflict(ctx, client.ConflictBackoff, create)
	} else {
		err = create()
	}
	if err != nil && opts.Overwrite && apierrors.IsAlreadyExists(err) {
		res, err = r.overwriteExisting(ctx, cli, obj)
	}
	if err != nil {
		resp.Diagnostics.Append(ErrorToDiagnostics(ResourceActionCreate, obj.GetName(), r.resourceName, err)...)
		return
	}

	if diag := SaveResourceToModelWithMetadata(ctx, res, &data, r.metadataTypeMap(), r.config.MetadataSaver); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	setState(data)
}

// overwriteExisting adopts a resource that already exists in Grafana (for example one
// created in the UI) when options.overwrite is set and Create collided on its name. It
// refuses to touch a resource that's already managed by a different manager identity, so
// overwrite can't silently steal ownership from another Terraform workspace or a
// provisioning/GitSync pipeline -- it only adopts resources that are currently unmanaged.
func (r *Resource[T, L]) overwriteExisting(ctx context.Context, cli *sdkresource.NamespacedClient[T, L], obj T) (T, error) {
	var zero T

	current, err := cli.Get(ctx, obj.GetName())
	if err != nil {
		return zero, err
	}

	currentMeta, err := utils.MetaAccessor(current)
	if err != nil {
		return zero, err
	}
	if currentProps, found := currentMeta.GetManagerProperties(); found && currentProps.Identity != "" {
		wantMeta, err := utils.MetaAccessor(obj)
		if err != nil {
			return zero, err
		}
		wantProps, _ := wantMeta.GetManagerProperties()
		if currentProps.Identity != wantProps.Identity {
			return zero, fmt.Errorf(
				"refusing to overwrite %q: it is already managed by %q",
				obj.GetName(), currentProps.Identity,
			)
		}
	}

	obj.SetResourceVersion(current.GetResourceVersion())

	var res T
	err = client.RetryOnConflict(ctx, client.ConflictBackoff, func() error {
		var uerr error
		res, uerr = cli.Update(ctx, obj, sdkresource.UpdateOptions{ResourceVersion: obj.GetResourceVersion()})
		if uerr != nil && apierrors.IsConflict(uerr) {
			if cur, gerr := cli.Get(ctx, obj.GetName()); gerr == nil {
				obj.SetResourceVersion(cur.GetResourceVersion())
			}
		}
		return uerr
	})

	return res, err
}

// Update updates the Grafana resource.
func (r *Resource[T, L]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	data, diags := getResourceModelFromData(ctx, req.Plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	secureVersion := types.Int64Null()
	previousSecureVersion := types.Int64Null()
	secureConfig := r.nullSecureObject()
	if r.hasSecureSchema() {
		secureConfig, diags = getSecureFromData(ctx, req.Plan, r.secureAttrTypes())
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		secureVersion, diags = getSecureVersionFromData(ctx, req.Plan)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		previousSecureVersion, diags = getSecureVersionFromData(ctx, req.State)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if r.config.UpdateDecider != nil {
		var prior ResourceModel
		if diag := req.State.Get(ctx, &prior); diag.HasError() {
			resp.Diagnostics.Append(diag...)
			return
		}

		skip, diag := r.config.UpdateDecider(ctx, req, data, prior)
		if diag.HasError() {
			resp.Diagnostics.Append(diag...)
			return
		}
		if skip {
			resp.Diagnostics.Append(resp.State.Set(ctx, &prior)...)
			return
		}
	}
	r.updateModel(ctx, req.Config, data, secureVersionChanged(secureVersion, previousSecureVersion), resp, func(updated ResourceModel) {
		resp.Diagnostics.Append(r.setStateWithSecure(ctx, &resp.State, updated, secureConfig, secureVersion)...)
	})
}

func (r *Resource[T, L]) updateModel(
	ctx context.Context,
	cfg tfsdk.Config,
	data ResourceModel,
	applySecure bool,
	resp *resource.UpdateResponse,
	setState func(updated ResourceModel),
) {
	parseData := data
	if r.config.UseConfigSpec {
		var config ResourceModel
		if diag := cfg.Get(ctx, &config); diag.HasError() {
			resp.Diagnostics.Append(diag...)
			return
		}
		parseData.Spec = config.Spec
	}

	obj, ok := r.config.Kind.Schema.ZeroValue().(T)
	if !ok {
		var t T
		resp.Diagnostics.AddError(
			"failed to instantiate resource",
			fmt.Sprintf("invalid type, expected: %T, got: %T", t, r.config.Kind.Schema.ZeroValue()),
		)

		return
	}

	if diag := ParseResourceFromModelWithMetadata(ctx, parseData, obj, r.config.SpecParser, r.config.MetadataParser); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	var opts ResourceOptions
	if diag := ParseResourceOptionsFromModel(ctx, data, &opts); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	if err := setManagerProperties(obj, r.managerIdentityFromOptions(data.Options), r.allowUIUpdatesFromOptions(data.Options)); err != nil {
		resp.Diagnostics.AddError("failed to set manager properties", err.Error())
		return
	}

	if applySecure {
		if diag := r.applySecureValues(ctx, cfg, obj, true); diag.HasError() {
			resp.Diagnostics.Append(diag...)
			return
		}
	}

	cli, diags := r.clientForModel(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	reqopts := sdkresource.UpdateOptions{
		ResourceVersion: obj.GetResourceVersion(),
	}

	if opts.Overwrite {
		reqopts.ResourceVersion = ""
	}

	var res T
	attempt := 0
	err := client.RetryOnConflict(ctx, client.ConflictBackoff, func() error {
		if attempt > 0 && !opts.Overwrite {
			current, err := cli.Get(ctx, obj.GetName())
			if err != nil {
				return err
			}

			obj.SetResourceVersion(current.GetResourceVersion())
			reqopts.ResourceVersion = current.GetResourceVersion()
		}
		attempt++

		var err error
		res, err = cli.Update(ctx, obj, reqopts)
		return err
	})
	if err != nil {
		resp.Diagnostics.Append(ErrorToDiagnostics(ResourceActionUpdate, obj.GetName(), r.resourceName, err)...)
		return
	}

	if diag := SaveResourceToModelWithMetadata(ctx, res, &data, r.metadataTypeMap(), r.config.MetadataSaver); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	setState(data)
}

// Delete deletes the Grafana resource.
func (r *Resource[T, L]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	data, diags := getResourceModelFromData(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.deleteModel(ctx, data, resp)
}

func (r *Resource[T, L]) deleteModel(ctx context.Context, data ResourceModel, resp *resource.DeleteResponse) {
	obj, ok := r.config.Kind.Schema.ZeroValue().(T)
	if !ok {
		var t T
		resp.Diagnostics.AddError(
			"failed to instantiate resource",
			fmt.Sprintf("invalid type, expected: %T, got: %T", t, r.config.Kind.Schema.ZeroValue()),
		)

		return
	}

	if diag := ParseResourceFromModelWithMetadata(ctx, data, obj, r.config.SpecParser, r.config.MetadataParser); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	// TODO: we currently don't have a use for this, but we might need it in the future,
	// once we figure out what to pass to [sdkresource.DeleteOptions].
	var opts ResourceOptions
	if diag := ParseResourceOptionsFromModel(ctx, data, &opts); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	cli, diags := r.clientForModel(data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := client.RetryWhile(ctx, client.DeleteBackoff, client.IsRetryableDeleteError, func() error {
		return cli.Delete(ctx, obj.GetName(), sdkresource.DeleteOptions{})
	}); err != nil {
		if apierrors.IsNotFound(err) {
			return
		}

		resp.Diagnostics.Append(ErrorToDiagnostics(ResourceActionDelete, obj.GetName(), r.resourceName, err)...)
		return
	}

	if r.config.WaitForDeletion {
		if err := r.waitForDeletion(ctx, cli, obj.GetName()); err != nil {
			resp.Diagnostics.Append(ErrorToDiagnostics(ResourceActionDelete, obj.GetName(), r.resourceName, err)...)
			return
		}
	}
}

// waitForDeletion blocks until the named object is gone from storage. App Platform deletes are
// asynchronous — the accepted DELETE only stamps a deletionTimestamp — so it re-reads the object
// and keeps waiting while it still exists (finalizers running) or a read transiently 5xxs,
// returning once the read is NotFound. A non-transient read error or an exhausted budget is
// surfaced so a stuck deletion fails loudly instead of Terraform silently proceeding to delete a
// dependency (e.g. the owning organization) that the still-present object blocks.
func (r *Resource[T, L]) waitForDeletion(ctx context.Context, cli *sdkresource.NamespacedClient[T, L], name string) error {
	return pollUntilDeleted(ctx, client.DeletionWaitBackoff, func(ctx context.Context) error {
		_, err := cli.Get(ctx, name)
		return err
	}, r.resourceName, name)
}

// pollUntilDeleted drives the deletion-wait state machine over an injected get function so the
// control flow can be exercised deterministically in tests (see waitForDeletion for the runtime
// wiring and rationale). get is expected to return a NotFound error once the object is gone.
func pollUntilDeleted(ctx context.Context, backoff wait.Backoff, get func(context.Context) error, resourceName, name string) error {
	err := wait.ExponentialBackoffWithContext(ctx, backoff, func(ctx context.Context) (bool, error) {
		gerr := get(ctx)
		switch {
		case apierrors.IsNotFound(gerr):
			return true, nil // fully deleted
		case gerr == nil:
			return false, nil // still terminating — keep waiting
		case client.IsRetryableServerError(gerr):
			return false, nil // transient read blip — keep waiting
		default:
			return false, gerr // unexpected error — surface it
		}
	})
	if wait.Interrupted(err) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("timed out waiting for %s %q to be deleted", resourceName, name)
	}
	return err
}

// ImportState imports the state of the Grafana resource.
func (r *Resource[T, L]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	r.importStateModel(ctx, req, resp, func(updated ResourceModel) {
		resp.Diagnostics.Append(
			r.setStateWithSecure(ctx, &resp.State, updated, r.nullSecureObject(), types.Int64Null())...,
		)
	})
}

func (r *Resource[T, L]) importStateModel(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
	setState func(updated ResourceModel),
) {
	// Import IDs may be either "<uid>" (provider-default org) or "<orgID>:<uid>" to import a
	// resource that lives in a specific self-hosted organization.
	orgID, name := splitImportID(req.ID)

	cli, diags := r.clientForOrg(orgID)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var res T
	err := client.RetryWhile(ctx, client.ReadBackoff, client.IsRetryableServerError, func() error {
		var gerr error
		res, gerr = cli.Get(ctx, name)
		return gerr
	})
	if err != nil {
		resp.Diagnostics.Append(ErrorToDiagnostics(ResourceActionRead, name, r.resourceName, err)...)
		return
	}

	var data ResourceModel
	if diag := SaveResourceToModelWithMetadata(ctx, res, &data, r.metadataTypeMap(), r.config.MetadataSaver); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	// Reflect the imported org into state so subsequent plans target the same namespace.
	if orgID > 0 {
		if diag := setMetadataOrgID(ctx, &data, orgID); diag.HasError() {
			resp.Diagnostics.Append(diag...)
			return
		}
	}

	if diag := r.config.SpecSaver(ctx, res, &data); diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}

	optsMap := map[string]attr.Value{
		"overwrite": types.BoolValue(true),
	}

	// Read manager properties from the live object for import.
	meta, err := utils.MetaAccessor(res)
	if err != nil {
		resp.Diagnostics.AddError("failed to read manager properties on import", err.Error())
		return
	}
	mgr, hasMgr := meta.GetManagerProperties()

	// Set manager_identity in the options if the object has a non-default identity.
	if hasMgr && mgr.Identity != "" && mgr.Identity != r.clientID {
		optsMap["manager_identity"] = types.StringValue(mgr.Identity)
	} else {
		optsMap["manager_identity"] = types.StringNull()
	}

	if _, ok := r.config.Schema.OptionsAttributes["allow_ui_updates"]; ok {
		allowUIUpdates := false
		if hasMgr {
			allowUIUpdates = mgr.AllowsEdits
		}
		optsMap["allow_ui_updates"] = types.BoolValue(allowUIUpdates)
	}

	opts, diag := types.ObjectValue(r.optionsTypeMap(), optsMap)
	if diag.HasError() {
		resp.Diagnostics.Append(diag...)
		return
	}
	data.Options = opts

	setState(data)
}

// SpecParser is a function that parses a resource spec from a Terraform model.
type SpecParser[T sdkresource.Object] func(ctx context.Context, src types.Object, dst T) diag.Diagnostics

// SecureParser parses secure values from Terraform config into the Grafana resource object.
// attrs contains the secure schema so parsers can map Terraform keys to API secure field names explicitly.
type SecureParser[T sdkresource.Object] func(ctx context.Context, secure types.Object, attrs map[string]SecureValueAttribute, dst T) diag.Diagnostics

// MetadataParser writes this resource's kind-specific metadata attributes (those declared in
// ResourceSpecSchema.MetadataBlocks) onto the API object. The shared attributes are handled
// by SetMetadataFromModel and must not be touched here.
type MetadataParser[T sdkresource.Object] func(ctx context.Context, metadata types.Object, dst T) diag.Diagnostics

// MetadataSaver reads this resource's kind-specific metadata attributes off the API object and
// writes them into dst, keyed by attribute name. Every key declared in
// ResourceSpecSchema.MetadataBlocks must be populated, otherwise building the metadata object
// fails.
type MetadataSaver[T sdkresource.Object] func(ctx context.Context, src T, dst map[string]attr.Value) diag.Diagnostics

// ParseResourceFromModelWithMetadata parses a resource model into a resource, additionally
// applying a per-resource MetadataParser when one is configured.
func ParseResourceFromModelWithMetadata[T sdkresource.Object](
	ctx context.Context, src ResourceModel, dst T, specParser SpecParser[T], metadataParser MetadataParser[T],
) diag.Diagnostics {
	var (
		diag = make(diag.Diagnostics, 0)
	)

	if diag := SetMetadataFromModel(ctx, src.Metadata, dst); diag.HasError() {
		return diag
	}

	if metadataParser != nil && !src.Metadata.IsNull() && !src.Metadata.IsUnknown() {
		if diag := metadataParser(ctx, src.Metadata, dst); diag.HasError() {
			return diag
		}
	}

	if diag := specParser(ctx, src.Spec, dst); diag.HasError() {
		return diag
	}

	return diag
}

// SpecSaver is a function that saves a resource spec to a Terraform model.
type SpecSaver[T sdkresource.Object] func(ctx context.Context, src T, dst *ResourceModel) diag.Diagnostics

// SaveResourceToModelWithMetadata saves a resource to a Terraform model, building the metadata
// object from metaTypes and letting a per-resource MetadataSaver contribute the kind-specific
// attributes. metaTypes must match the resource's metadata schema exactly.
func SaveResourceToModelWithMetadata[T sdkresource.Object](
	ctx context.Context, src T, dst *ResourceModel,
	metaTypes map[string]attr.Type, metadataSaver MetadataSaver[T],
) diag.Diagnostics {
	diag := make(diag.Diagnostics, 0)

	// GetModelFromMetadata overwrites every shared field from the API object, so there is
	// nothing to carry over from the prior state and no need to deserialize dst.Metadata
	// first — which would fail anyway once the object carries kind-specific attributes that
	// ResourceMetadataModel does not declare.
	var meta ResourceMetadataModel
	if diag := GetModelFromMetadata(ctx, src, &meta); diag.HasError() {
		return diag
	}

	// org_id is not stored server-side, so carry it over from the prior model (state/plan)
	// rather than from the API object.
	meta.OrgID = orgIDValueFromMetadata(dst.Metadata)

	values := map[string]attr.Value{
		"uuid":        meta.UUID,
		"uid":         meta.UID,
		"org_id":      meta.OrgID,
		"folder_uid":  meta.FolderUID,
		"version":     meta.Version,
		"url":         meta.URL,
		"annotations": meta.Annotations,
	}

	if metadataSaver != nil {
		if diag := metadataSaver(ctx, src, values); diag.HasError() {
			return diag
		}
	}

	metadata, diags := types.ObjectValue(metaTypes, values)
	if diags.HasError() {
		return diags
	}
	dst.Metadata = metadata

	dst.ID = meta.UUID

	return diag
}

// GetModelFromMetadata gets the metadata of a resource from the Terraform model.
func GetModelFromMetadata(
	ctx context.Context, src sdkresource.Object, dst *ResourceMetadataModel,
) diag.Diagnostics {
	diag := make(diag.Diagnostics, 0)

	meta, err := utils.MetaAccessor(src)
	if err != nil {
		diag.AddError("failed to get metadata accessor", err.Error())
		return diag
	}

	if folder := meta.GetFolder(); folder != "" {
		dst.FolderUID = types.StringValue(folder)
	} else {
		dst.FolderUID = types.StringNull()
	}

	dst.UUID = types.StringValue(string(src.GetUID()))
	dst.UID = types.StringValue(src.GetName())
	dst.Version = types.StringValue(src.GetResourceVersion())
	dst.URL = types.StringValue(meta.GetSelfLink())

	annotations := map[string]string{}
	for k, v := range meta.GetAnnotations() {
		// grafana.com/access/* annotations (e.g. grafana.com/access/canDelete) are
		// computed by the server from the caller's permissions on every read. They
		// are never user-configurable and would otherwise show up as permanent diff
		// noise in the state.
		if strings.HasPrefix(k, "grafana.com/access/") {
			continue
		}
		// grafana.com/provenance is stamped by resources that expose a dedicated
		// disable_provenance attribute (e.g. routingtree's spec.disable_provenance).
		// Its value only changes when the user toggles that attribute, so surfacing
		// it again here would be redundant diff noise.
		if k == "grafana.com/provenance" {
			continue
		}
		// grafana.app/updatedBy and grafana.app/updatedTimestamp are rewritten by
		// the server on every write, so the value after an apply can never match
		// the plan. Keeping them makes every update fail with "inconsistent result
		// after apply" when users ignore_changes individual annotation keys.
		if k == "grafana.app/updatedBy" || k == "grafana.app/updatedTimestamp" {
			continue
		}
		annotations[k] = v
	}
	if len(annotations) > 0 {
		dst.Annotations, _ = types.MapValueFrom(ctx, types.StringType, annotations)
	} else {
		dst.Annotations = types.MapNull(types.StringType)
	}

	return diag
}

// SetMetadataFromModel sets the metadata of a resource from the Terraform config.
func SetMetadataFromModel(
	ctx context.Context, src types.Object, dst sdkresource.Object,
) diag.Diagnostics {
	diag := make(diag.Diagnostics, 0)
	if src.IsNull() || src.IsUnknown() {
		return diag
	}

	// Read the shared fields off the attribute map rather than deserializing into
	// ResourceMetadataModel: the object may also carry kind-specific attributes (declared via
	// ResourceSpecSchema.MetadataBlocks) that the struct does not declare, which the
	// framework rejects as a struct/object mismatch. Those are handled by MetadataParser.
	mod, modDiags := baseMetadataFromObject(src)
	if modDiags.HasError() {
		return modDiags
	}

	meta, err := utils.MetaAccessor(dst)
	if err != nil {
		diag.AddError("failed to get metadata accessor", err.Error())
		return diag
	}

	meta.SetUID(k8stypes.UID(mod.UUID.ValueString()))
	meta.SetName(mod.UID.ValueString())
	meta.SetFolder(mod.FolderUID.ValueString())
	meta.SetResourceVersion(mod.Version.ValueString())

	return diag
}

// baseMetadataFromObject extracts the shared metadata fields from a metadata object, ignoring
// any kind-specific attributes it may also carry (those are handled by MetadataParser).
//
// `uid` becomes the object name, so a missing or wrongly typed one is an error rather than a
// silently empty name — that would otherwise issue a request against "". The remaining fields
// are tolerated as absent, matching the lenient struct deserialization this replaced
// (UnhandledNullAsEmpty / UnhandledUnknownAsEmpty).
func baseMetadataFromObject(src types.Object) (ResourceMetadataModel, diag.Diagnostics) {
	var (
		mod   ResourceMetadataModel
		diags diag.Diagnostics
	)
	attrs := src.Attributes()

	uid, ok := attrs["uid"].(types.String)
	if !ok {
		diags.AddError(
			"Invalid resource metadata",
			fmt.Sprintf("Expected metadata.uid to be a string, got %T. This is a bug in the provider.", attrs["uid"]),
		)
		return mod, diags
	}
	mod.UID = uid

	if v, ok := attrs["uuid"].(types.String); ok {
		mod.UUID = v
	}
	if v, ok := attrs["folder_uid"].(types.String); ok {
		mod.FolderUID = v
	}
	if v, ok := attrs["version"].(types.String); ok {
		mod.Version = v
	}
	if v, ok := attrs["url"].(types.String); ok {
		mod.URL = v
	}
	if v, ok := attrs["annotations"].(types.Map); ok {
		mod.Annotations = v
	}

	return mod, diags
}

// ResourceOptions is a struct for the options of a Grafana resource.
type ResourceOptions struct {
	Overwrite bool
	Validate  bool
	LintRules []string
}

// ParseResourceOptionsFromModel parses the options of a resource from the Terraform model.
// It reads attributes directly from the object map rather than using struct deserialization,
// because the set of options attributes varies per resource (e.g. allow_ui_updates is
// only present on dashboard resources).
func ParseResourceOptionsFromModel(
	_ context.Context, src ResourceModel, dst *ResourceOptions,
) diag.Diagnostics {
	if src.Options.IsNull() || src.Options.IsUnknown() {
		return nil
	}

	attrs := src.Options.Attributes()
	if v, ok := attrs["overwrite"].(types.Bool); ok {
		dst.Overwrite = v.ValueBool()
	}

	return nil
}

// setManagerProperties ensures that the manager properties of a resource are set to the correct values.
// If they already are set correctly, it will do nothing.
func setManagerProperties(obj sdkresource.Object, clientID string, allowUIUpdates bool) error {
	meta, err := utils.MetaAccessor(obj)
	if err != nil {
		// This should never happen, but we'll add this error for extra safety.
		return fmt.Errorf("failed to configure resource metadata: %w", err)
	}

	desired := utils.ManagerProperties{
		Kind:        utils.ManagerKindTerraform,
		Identity:    clientID,
		AllowsEdits: allowUIUpdates,
	}

	ex, found := meta.GetManagerProperties()
	if !found || ex != desired {
		meta.SetManagerProperties(desired)
	}

	return nil
}

// baseMetadataSchemaAttributes returns the metadata attributes shared by every App Platform
// resource. Kind-specific extras are declared as MetadataBlocks and merged into the
// metadata block by Schema.
func baseMetadataSchemaAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		// Specified by user
		"uid": schema.StringAttribute{
			Required:    true,
			Description: "The unique identifier of the resource.",
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.RequiresReplace(),
			},
		},
		"org_id": schema.Int64Attribute{
			Optional: true,
			Description: "The Grafana organization ID this resource belongs to, for self-hosted OSS or Enterprise Grafana. " +
				"When set, it overrides the provider's `org_id` for this resource only, so a single provider configuration " +
				"can manage App Platform resources across multiple organizations. Not supported on Grafana Cloud (configure a " +
				"stack with `stack_id` instead). Changing this value forces the resource to be recreated in the new organization.",
			Validators: []validator.Int64{
				int64validator.AtLeast(1),
			},
			PlanModifiers: []planmodifier.Int64{
				int64planmodifier.RequiresReplace(),
			},
		},
		"folder_uid": schema.StringAttribute{
			Optional: true,
			Description: "The UID of the folder to save the resource in. " +
				"For example, it's supported for dashboards and folders. To know if it's supported for the specific resource you're using check the documentation.",
		},
		//
		// TODO: add labels
		//

		"annotations": schema.MapAttribute{
			Computed:    true,
			ElementType: types.StringType,
			Description: "Annotations of the resource.",
		},

		// Computed by API
		"uuid": schema.StringAttribute{
			Computed:    true,
			Description: "The globally unique identifier of a resource, used by the API for tracking.",
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"url": schema.StringAttribute{
			Computed:    true,
			Description: "The full URL of the resource.",
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"version": schema.StringAttribute{
			Computed:    true,
			Description: "The version of the resource.",
		},
	}
}

// baseMetadataTypeMap returns the attr.Type map for the shared metadata attributes,
// derived from the schema so the two cannot drift apart.
func baseMetadataTypeMap() map[string]attr.Type {
	attrs := baseMetadataSchemaAttributes()

	m := make(map[string]attr.Type, len(attrs))
	for k, v := range attrs {
		m[k] = v.GetType()
	}
	return m
}

// metadataTypeMap returns the attr.Type map for the metadata block, matching the schema —
// the shared attributes plus any per-resource MetadataBlocks.
func (r *Resource[T, L]) metadataTypeMap() map[string]attr.Type {
	m := baseMetadataTypeMap()
	for k, v := range r.config.Schema.MetadataBlocks {
		m[k] = v.Type()
	}
	return m
}

// optionsSchemaAttributes returns the schema attributes for the options block,
// merging base attributes with any per-resource OptionsAttributes.
func (r *Resource[T, L]) optionsSchemaAttributes() map[string]schema.Attribute {
	attrs := map[string]schema.Attribute{
		"overwrite": schema.BoolAttribute{
			Optional:    true,
			Description: "Set to true if you want to overwrite existing resource with newer version, same resource title in folder or same resource uid.",
		},
		"manager_identity": schema.StringAttribute{
			Optional:    true,
			Description: "Override the identity stamped on this resource's manager metadata. Defaults to \"" + DefaultManagerIdentity + "\". Use this to distinguish resources managed by different Terraform workspaces targeting the same Grafana instance.",
		},
	}
	for k, v := range r.config.Schema.OptionsAttributes {
		attrs[k] = v
	}
	return attrs
}

// optionsTypeMap returns the attr.Type map for the options block, matching the schema.
func (r *Resource[T, L]) optionsTypeMap() map[string]attr.Type {
	m := map[string]attr.Type{
		"overwrite":        types.BoolType,
		"manager_identity": types.StringType,
	}
	for k, v := range r.config.Schema.OptionsAttributes {
		m[k] = v.GetType()
	}
	return m
}

// allowUIUpdatesFromOptions reads allow_ui_updates from the options object.
// Returns false if the resource does not support it or the value is not set.
func (r *Resource[T, L]) allowUIUpdatesFromOptions(opts types.Object) bool {
	if opts.IsNull() || opts.IsUnknown() {
		return false
	}
	if _, ok := r.config.Schema.OptionsAttributes["allow_ui_updates"]; !ok {
		return false
	}
	v, ok := opts.Attributes()["allow_ui_updates"]
	if !ok {
		return false
	}
	bv, ok := v.(types.Bool)
	if !ok {
		return false
	}
	return bv.ValueBool()
}

// managerIdentityFromOptions reads manager_identity from the options object.
// Falls back to r.clientID (the provider-level default) when not configured.
func (r *Resource[T, L]) managerIdentityFromOptions(opts types.Object) string {
	if opts.IsNull() || opts.IsUnknown() {
		return r.clientID
	}
	v, ok := opts.Attributes()["manager_identity"]
	if !ok {
		return r.clientID
	}
	sv, ok := v.(types.String)
	if !ok || sv.IsNull() || sv.IsUnknown() {
		return r.clientID
	}
	return sv.ValueString()
}

func formatResourceType(kind sdkresource.Kind) string {
	g := strings.Split(kind.Group(), ".")[0]
	return fmt.Sprintf("grafana_apps_%s_%s_%s", g, strings.ToLower(kind.Kind()), kind.Version())
}

func (r *Resource[T, L]) hasSecureSchema() bool {
	return len(r.config.Schema.SecureValueAttributes) > 0
}

func (r *Resource[T, L]) secureAttrTypes() map[string]attr.Type {
	attrTypes := make(map[string]attr.Type, len(r.config.Schema.SecureValueAttributes))
	for name := range r.config.Schema.SecureValueAttributes {
		attrTypes[name] = secureValueMapType()
	}

	return attrTypes
}

func secureValueMapType() attr.Type {
	return types.MapType{
		ElemType: types.StringType,
	}
}

// secureValueObjectType is kept as a compatibility alias for tests/helpers.
func secureValueObjectType() attr.Type {
	return secureValueMapType()
}

func (r *Resource[T, L]) nullSecureObject() types.Object {
	return types.ObjectNull(r.secureAttrTypes())
}

func (r *Resource[T, L]) emptySecureObject() types.Object {
	attrTypes := r.secureAttrTypes()
	attrs := make(map[string]attr.Value, len(attrTypes))
	for name := range attrTypes {
		attrs[name] = types.MapNull(types.StringType)
	}

	secure, diags := types.ObjectValue(attrTypes, attrs)
	if diags.HasError() {
		return types.ObjectNull(attrTypes)
	}

	return secure
}

func (r *Resource[T, L]) secureStateObject(configured types.Object) types.Object {
	if configured.IsNull() || configured.IsUnknown() {
		return r.nullSecureObject()
	}
	return r.emptySecureObject()
}

func (r *Resource[T, L]) parseSecureValues(ctx context.Context, cfg tfsdk.Config, dst T) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	secureObj := r.nullSecureObject()

	if r.config.SecureParser == nil {
		diags.AddError("failed to parse secure values", "SecureValueAttributes is configured, but SecureParser is nil.")
		return secureObj, diags
	}

	secureValues := make(map[string]attr.Value, len(r.config.Schema.SecureValueAttributes))
	if rawSecureValues, err := secureValuesFromRawConfig(cfg.Raw, r.config.Schema.SecureValueAttributes); err == nil {
		secureValues = rawSecureValues
	} else {
		for name := range r.config.Schema.SecureValueAttributes {
			fieldValue := types.MapNull(types.StringType)
			diags.Append(cfg.GetAttribute(ctx, path.Root("secure").AtName(name), &fieldValue)...)
			if diags.HasError() {
				return secureObj, diags
			}
			secureValues[name] = fieldValue
		}
	}

	parsedSecureObj, objDiags := types.ObjectValue(r.secureAttrTypes(), secureValues)
	diags.Append(objDiags...)
	if diags.HasError() {
		return secureObj, diags
	}
	secureObj = parsedSecureObj

	diags.Append(r.config.SecureParser(ctx, secureObj, r.config.Schema.SecureValueAttributes, dst)...)
	return secureObj, diags
}

func secureValuesFromRawConfig(raw tftypes.Value, attrs map[string]SecureValueAttribute) (map[string]attr.Value, error) {
	values := make(map[string]attr.Value, len(attrs))
	for name := range attrs {
		values[name] = types.MapNull(types.StringType)
	}

	if !raw.IsKnown() || raw.IsNull() {
		return values, nil
	}

	var root map[string]tftypes.Value
	if err := raw.As(&root); err != nil {
		return nil, fmt.Errorf("failed to decode raw config root: %w", err)
	}

	secureRaw, ok := root["secure"]
	if !ok || !secureRaw.IsKnown() || secureRaw.IsNull() {
		return values, nil
	}

	var secureFields map[string]tftypes.Value
	if err := secureRaw.As(&secureFields); err != nil {
		return nil, fmt.Errorf("failed to decode raw secure block: %w", err)
	}

	for name := range attrs {
		fieldRaw, ok := secureFields[name]
		if !ok {
			continue
		}

		fieldValue, err := secureInlineMapFromRaw(fieldRaw)
		if err != nil {
			return nil, fmt.Errorf("failed to decode raw secure.%s field: %w", name, err)
		}
		values[name] = fieldValue
	}

	return values, nil
}

func secureInlineMapFromRaw(v tftypes.Value) (types.Map, error) {
	if !v.IsKnown() || v.IsNull() {
		return types.MapNull(types.StringType), nil
	}

	var field map[string]tftypes.Value
	if err := v.As(&field); err != nil {
		return types.MapNull(types.StringType), err
	}

	elements := make(map[string]attr.Value, len(field))
	for key, value := range field {
		if !value.IsKnown() || value.IsNull() {
			elements[key] = types.StringNull()
			continue
		}

		var str string
		if err := value.As(&str); err != nil {
			return types.MapNull(types.StringType), err
		}
		elements[key] = types.StringValue(str)
	}

	result, diags := types.MapValue(types.StringType, elements)
	if diags.HasError() {
		return types.MapNull(types.StringType), fmt.Errorf("failed to build secure map value")
	}

	return result, nil
}

func (r *Resource[T, L]) applySecureValues(
	ctx context.Context,
	cfg tfsdk.Config,
	dst T,
	reconcileMissingKeys bool,
) diag.Diagnostics {
	var diags diag.Diagnostics
	if !r.hasSecureSchema() {
		return diags
	}

	secureObj, parseDiags := r.parseSecureValues(ctx, cfg, dst)
	diags.Append(parseDiags...)
	if diags.HasError() {
		return diags
	}

	if reconcileMissingKeys {
		if err := applySchemaBasedSecureRemovals(dst, secureObj, r.config.Schema.SecureValueAttributes); err != nil {
			diags.AddError("failed to reconcile secure values", err.Error())
		}
	}

	return diags
}

func secureValueAPIName(terraformKey string, secureAttr SecureValueAttribute) string {
	if secureAttr.APIName != "" {
		return secureAttr.APIName
	}
	return terraformKey
}

// DefaultSecureParser converts secure fields into InlineSecureValues and writes
// them to dst's Secure map/struct fields.
// Supported field shape for each secure key:
// - object with exactly one of `name` or `create`
func DefaultSecureParser[T sdkresource.Object](ctx context.Context, secure types.Object, attrs map[string]SecureValueAttribute, dst T) diag.Diagnostics {
	var diags diag.Diagnostics
	if secure.IsNull() || secure.IsUnknown() {
		return diags
	}

	secureValues := make(apicommon.InlineSecureValues)
	for fieldName, fieldValue := range secure.Attributes() {
		parsedValue, shouldSet, fieldDiags := parseInlineSecureValue(fieldName, fieldValue)
		diags.Append(fieldDiags...)
		if fieldDiags.HasError() || !shouldSet {
			continue
		}

		apiName := secureValueAPIName(fieldName, attrs[fieldName])
		secureValues[apiName] = parsedValue
	}

	if diags.HasError() || len(secureValues) == 0 {
		return diags
	}

	if err := setDefaultSecureValues(dst, secureValues); err != nil {
		diags.AddError("failed to parse secure values", fmt.Sprintf("failed to set secure values: %s", err.Error()))
		return diags
	}

	return diags
}

func parseInlineSecureValue(fieldName string, fieldValue attr.Value) (apicommon.InlineSecureValue, bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	if fieldValue == nil || fieldValue.IsNull() || fieldValue.IsUnknown() {
		return apicommon.InlineSecureValue{}, false, diags
	}

	attrs, err := secureFieldValues(fieldValue)
	if err != nil {
		diags.AddError(
			"failed to parse secure values",
			fmt.Sprintf("secure field %q has unsupported type %T; expected map/object with `name` or `create`", fieldName, fieldValue),
		)

		return apicommon.InlineSecureValue{}, false, diags
	}
	for key := range attrs {
		if key == "name" || key == "create" {
			continue
		}

		diags.AddError(
			"failed to parse secure values",
			fmt.Sprintf("secure field %q object contains unsupported key %q; only `name` and `create` are allowed", fieldName, key),
		)
	}
	if diags.HasError() {
		return apicommon.InlineSecureValue{}, false, diags
	}

	nameValue := attrs["name"]
	createValue := attrs["create"]

	name, hasConfiguredName, nameDiags := configuredSecureStringValue(fieldName, "name", nameValue)
	diags.Append(nameDiags...)
	create, hasConfiguredCreate, createDiags := configuredSecureStringValue(fieldName, "create", createValue)
	diags.Append(createDiags...)
	if diags.HasError() {
		return apicommon.InlineSecureValue{}, false, diags
	}

	switch {
	case hasConfiguredName && hasConfiguredCreate:
		diags.AddError(
			"failed to parse secure values",
			fmt.Sprintf("secure field %q object must set exactly one of `name` or `create`", fieldName),
		)
		return apicommon.InlineSecureValue{}, false, diags
	case hasConfiguredName:
		if strings.TrimSpace(name) == "" {
			diags.AddError(
				"failed to parse secure values",
				fmt.Sprintf("secure field %q object `name` must not be empty", fieldName),
			)
			return apicommon.InlineSecureValue{}, false, diags
		}
		return apicommon.InlineSecureValue{Name: name}, true, diags
	case hasConfiguredCreate:
		if create == "" {
			diags.AddError(
				"failed to parse secure values",
				fmt.Sprintf("secure field %q object `create` must not be empty", fieldName),
			)
			return apicommon.InlineSecureValue{}, false, diags
		}
		return apicommon.InlineSecureValue{Create: apicommon.NewSecretValue(create)}, true, diags
	default:
		return apicommon.InlineSecureValue{}, false, diags
	}
}

func secureFieldValues(value attr.Value) (map[string]attr.Value, error) {
	switch v := value.(type) {
	case types.Object:
		return v.Attributes(), nil
	case types.Map:
		return v.Elements(), nil
	default:
		return nil, fmt.Errorf("unsupported secure field type %T", value)
	}
}

func configuredSecureStringValue(fieldName, attributeName string, value attr.Value) (string, bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	if value == nil || value.IsNull() || value.IsUnknown() {
		return "", false, diags
	}

	stringValue, ok := value.(types.String)
	if !ok {
		diags.AddError(
			"failed to parse secure values",
			fmt.Sprintf(
				"secure field %q object `%s` has unsupported type %T; expected string",
				fieldName,
				attributeName,
				value,
			),
		)
		return "", false, diags
	}

	return stringValue.ValueString(), true, diags
}

func setDefaultSecureValues[T sdkresource.Object](dst T, secureValues apicommon.InlineSecureValues) error {
	v := reflect.ValueOf(dst)
	if !v.IsValid() {
		return fmt.Errorf("destination object is invalid")
	}

	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return fmt.Errorf("destination object is nil")
		}
		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		return fmt.Errorf("destination object type %T is not a struct", dst)
	}

	secureField := v.FieldByName("Secure")
	if !secureField.IsValid() || !secureField.CanSet() {
		return fmt.Errorf("destination object type %T does not have a settable Secure field", dst)
	}

	for secureField.Kind() == reflect.Pointer {
		if secureField.IsNil() {
			secureField.Set(reflect.New(secureField.Type().Elem()))
		}
		secureField = secureField.Elem()
	}

	switch secureField.Kind() {
	case reflect.Struct:
		return setStructSecureValues(secureField, secureValues)
	case reflect.Map:
		return setMapSecureValues(secureField, secureValues)
	default:
		return fmt.Errorf(
			"destination object type %T has unsupported Secure field kind %s; expected struct or map",
			dst,
			secureField.Kind(),
		)
	}
}

func setStructSecureValues(v reflect.Value, secureValues apicommon.InlineSecureValues) error {
	indexByKey := make(map[string]int, v.NumField())

	for i := 0; i < v.NumField(); i++ {
		fieldValue := v.Field(i)
		if !fieldValue.IsValid() || !fieldValue.CanSet() {
			continue
		}

		fieldType := v.Type().Field(i)
		jsonName := jsonFieldName(fieldType)
		if jsonName == "-" {
			continue
		}

		indexByKey[jsonName] = i
	}

	var unknownKeys []string
	for key, value := range secureValues {
		fieldIndex, ok := indexByKey[key]
		if !ok {
			unknownKeys = append(unknownKeys, key)
			continue
		}

		field := v.Field(fieldIndex)
		incoming := reflect.ValueOf(value)
		if incoming.Type().AssignableTo(field.Type()) {
			field.Set(incoming)
			continue
		}
		if incoming.Type().ConvertibleTo(field.Type()) {
			field.Set(incoming.Convert(field.Type()))
			continue
		}

		return fmt.Errorf("secure field %q has unsupported destination type %s", key, field.Type())
	}

	if len(unknownKeys) > 0 {
		sort.Strings(unknownKeys)
		return fmt.Errorf("invalid secure value key: %v", unknownKeys)
	}

	return nil
}

func setMapSecureValues(v reflect.Value, secureValues apicommon.InlineSecureValues) error {
	if v.IsNil() {
		v.Set(reflect.MakeMapWithSize(v.Type(), len(secureValues)))
	}

	keyType := v.Type().Key()
	elemType := v.Type().Elem()

	for key, value := range secureValues {
		mapKey := reflect.ValueOf(key)
		if !mapKey.Type().AssignableTo(keyType) {
			if !mapKey.Type().ConvertibleTo(keyType) {
				return fmt.Errorf("secure map key type %s is not assignable to %s", mapKey.Type(), keyType)
			}
			mapKey = mapKey.Convert(keyType)
		}

		mapValue := reflect.ValueOf(value)
		if !mapValue.Type().AssignableTo(elemType) {
			if !mapValue.Type().ConvertibleTo(elemType) {
				return fmt.Errorf("secure map value type %s is not assignable to %s", mapValue.Type(), elemType)
			}
			mapValue = mapValue.Convert(elemType)
		}

		v.SetMapIndex(mapKey, mapValue)
	}

	return nil
}

// inlineSecureValueSubresource returns a JSON-safe subresource payload for InlineSecureValue.
// `create` is explicitly exposed here so API requests carry raw secret material instead of
// RawSecureValue's redacted JSON form.
func inlineSecureValueSubresource(value apicommon.InlineSecureValue) map[string]any {
	subresource := make(map[string]any, 3)

	if !value.Create.IsZero() {
		create := value.Create
		// DangerouslyExposeAndConsumeValue is consume-once; keep subresource payload construction single-use.
		subresource["create"] = (&create).DangerouslyExposeAndConsumeValue()
	}
	if value.Name != "" {
		subresource["name"] = value.Name
	}
	if value.Remove {
		subresource["remove"] = true
	}

	return subresource
}

func jsonFieldName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "" {
		return field.Name
	}

	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		return field.Name
	}

	return name
}

func buildSecureValueSchemaAttributes(attrs map[string]SecureValueAttribute) (map[string]schema.Attribute, diag.Diagnostics) {
	secureAttrs := make(map[string]schema.Attribute, len(attrs))
	var diags diag.Diagnostics
	apiNameToTerraformKey := make(map[string]string, len(attrs))

	names := make([]string, 0, len(attrs))
	for name := range attrs {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		secureAttr := attrs[name]
		switch {
		case secureAttr.Required && secureAttr.Optional:
			diags.AddError(
				"Invalid secure value attribute configuration",
				fmt.Sprintf("Secure value attribute %q cannot be both required and optional.", name),
			)
			continue
		case !secureAttr.Required && !secureAttr.Optional:
			secureAttr.Optional = true
		}

		apiName := secureValueAPIName(name, secureAttr)
		if strings.TrimSpace(apiName) == "" {
			diags.AddError(
				"Invalid secure value attribute configuration",
				fmt.Sprintf("Secure value attribute %q has an empty APIName; provide a non-empty value or omit APIName.", name),
			)
			continue
		}

		if existingTerraformKey, exists := apiNameToTerraformKey[apiName]; exists {
			diags.AddError(
				"Invalid secure value attribute configuration",
				fmt.Sprintf(
					"Secure value attributes %q and %q map to the same APIName %q; APIName values must be unique.",
					existingTerraformKey,
					name,
					apiName,
				),
			)
			continue
		}
		apiNameToTerraformKey[apiName] = name

		secureAttrs[name] = schema.MapAttribute{
			Description:         secureAttr.Description,
			MarkdownDescription: secureAttr.MarkdownDescription,
			DeprecationMessage:  secureAttr.DeprecationMessage,
			Required:            secureAttr.Required,
			Optional:            secureAttr.Optional,
			WriteOnly:           true,
			ElementType:         types.StringType,
		}
	}

	return secureAttrs, diags
}

type secureVersionValidator struct{}

func (v secureVersionValidator) Description(ctx context.Context) string {
	return "Requires `secure_version` when secure values are configured."
}

func (v secureVersionValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v secureVersionValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var secure types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secure"), &secure)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var secureVersion types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("secure_version"), &secureVersion)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateSecureVersionRequirement(secure, secureVersion)...)
}

func validateSecureVersionRequirement(secure types.Object, secureVersion types.Int64) diag.Diagnostics {
	var diags diag.Diagnostics
	if !secureVersionRequired(secure) || secureVersion.IsUnknown() || !secureVersion.IsNull() {
		return diags
	}

	diags.AddAttributeError(
		path.Root("secure_version"),
		"Missing secure version",
		"Set `secure_version = 1` when using the `secure` block, then increment it whenever you want Terraform to re-apply secure values.",
	)

	return diags
}

func secureVersionRequired(secure types.Object) bool {
	if secure.IsNull() || secure.IsUnknown() {
		return false
	}

	for _, value := range secure.Attributes() {
		if hasSecureValueInput(value) {
			return true
		}
	}

	return false
}

func hasSecureValueInput(value attr.Value) bool {
	if value == nil || value.IsNull() {
		return false
	}

	if value.IsUnknown() {
		return true
	}

	attrs, err := secureFieldValues(value)
	if err != nil {
		return false
	}

	for _, nestedValue := range attrs {
		if nestedValue == nil || nestedValue.IsNull() {
			continue
		}

		return true
	}

	return false
}

func configuredSecureAPIKeySet(secure types.Object, attrs map[string]SecureValueAttribute) map[string]struct{} {
	configured := make(map[string]struct{}, len(attrs))
	if secure.IsNull() || secure.IsUnknown() {
		return configured
	}

	for key, value := range secure.Attributes() {
		if !hasConfiguredSecureValue(value) {
			continue
		}

		configured[secureValueAPIName(key, attrs[key])] = struct{}{}
	}

	return configured
}

func hasConfiguredSecureValue(value attr.Value) bool {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return false
	}

	attrs, err := secureFieldValues(value)
	if err != nil {
		return false
	}

	for _, nestedValue := range attrs {
		if nestedValue == nil || nestedValue.IsNull() || nestedValue.IsUnknown() {
			continue
		}

		return true
	}

	return false
}

func applySchemaBasedSecureRemovals[T sdkresource.Object](dst T, secure types.Object, attrs map[string]SecureValueAttribute) error {
	configured := configuredSecureAPIKeySet(secure, attrs)
	removals := make(apicommon.InlineSecureValues)

	for terraformKey, secureAttr := range attrs {
		apiKey := secureValueAPIName(terraformKey, secureAttr)
		if _, found := configured[apiKey]; found {
			continue
		}

		removals[apiKey] = apicommon.InlineSecureValue{Remove: true}
	}

	if len(removals) == 0 {
		return nil
	}

	return setDefaultSecureValues(dst, removals)
}

type resourceData interface {
	GetAttribute(ctx context.Context, path path.Path, target interface{}) diag.Diagnostics
}

type stateData interface {
	SetAttribute(ctx context.Context, path path.Path, val interface{}) diag.Diagnostics
}

func getResourceModelFromData(ctx context.Context, src resourceData) (ResourceModel, diag.Diagnostics) {
	var (
		data  ResourceModel
		diags diag.Diagnostics
	)

	diags.Append(src.GetAttribute(ctx, path.Root("id"), &data.ID)...)
	diags.Append(src.GetAttribute(ctx, path.Root("metadata"), &data.Metadata)...)
	diags.Append(src.GetAttribute(ctx, path.Root("spec"), &data.Spec)...)
	diags.Append(src.GetAttribute(ctx, path.Root("options"), &data.Options)...)

	return data, diags
}

func getSecureVersionFromData(ctx context.Context, src resourceData) (types.Int64, diag.Diagnostics) {
	var (
		secureVersion types.Int64
		diags         diag.Diagnostics
	)

	diags.Append(src.GetAttribute(ctx, path.Root("secure_version"), &secureVersion)...)
	return secureVersion, diags
}

func secureVersionChanged(current, previous types.Int64) bool {
	switch {
	case current.IsUnknown() || previous.IsUnknown():
		return true
	case current.IsNull() && previous.IsNull():
		return false
	case current.IsNull() != previous.IsNull():
		return true
	default:
		return current.ValueInt64() != previous.ValueInt64()
	}
}

func getSecureFromData(ctx context.Context, src resourceData, attrTypes map[string]attr.Type) (types.Object, diag.Diagnostics) {
	var (
		secure types.Object
		diags  diag.Diagnostics
	)

	diags.Append(src.GetAttribute(ctx, path.Root("secure"), &secure)...)
	if secure.IsNull() || secure.IsUnknown() {
		return types.ObjectNull(attrTypes), diags
	}

	return secure, diags
}

func setBaseState(ctx context.Context, state stateData, data ResourceModel) diag.Diagnostics {
	// IMPORTANT: keep base attributes in sync with ResourceModel fields.
	var diags diag.Diagnostics

	diags.Append(state.SetAttribute(ctx, path.Root("id"), data.ID)...)
	diags.Append(state.SetAttribute(ctx, path.Root("metadata"), data.Metadata)...)
	diags.Append(state.SetAttribute(ctx, path.Root("spec"), data.Spec)...)
	diags.Append(state.SetAttribute(ctx, path.Root("options"), data.Options)...)

	return diags
}

func (r *Resource[T, L]) setState(
	ctx context.Context,
	state stateData,
	data ResourceModel,
	secureVersion types.Int64,
) diag.Diagnostics {
	return r.setStateWithSecure(ctx, state, data, r.nullSecureObject(), secureVersion)
}

func (r *Resource[T, L]) setStateWithSecure(
	ctx context.Context,
	state stateData,
	data ResourceModel,
	secureConfigured types.Object,
	secureVersion types.Int64,
) diag.Diagnostics {
	if !r.hasSecureSchema() {
		return setBaseState(ctx, state, data)
	}

	return r.setSecureState(ctx, state, data, secureConfigured, secureVersion)
}

func (r *Resource[T, L]) setSecureState(
	ctx context.Context,
	state stateData,
	data ResourceModel,
	secureConfigured types.Object,
	secureVersion types.Int64,
) diag.Diagnostics {
	diags := setBaseState(ctx, state, data)
	diags.Append(state.SetAttribute(ctx, path.Root("secure"), r.secureStateObject(secureConfigured))...)
	diags.Append(state.SetAttribute(ctx, path.Root("secure_version"), secureVersion)...)

	return diags
}
