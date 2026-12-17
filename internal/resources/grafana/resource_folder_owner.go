package grafana

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/grafana/authlib/claims"
	sdk "github.com/grafana/grafana-app-sdk/resource"
	"github.com/grafana/grafana-openapi-client-go/client/signed_in_user"
	"github.com/grafana/grafana-openapi-client-go/client/teams"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
)

const folderOwnerName = "grafana_folder_owner"
const managedTeamKey = "managed_team_uid"
const ownerOperationAnnotation = "terraform.grafana.com/folder-owner-operation"
const teamOwnerAPIVersion = "iam.grafana.app/v0alpha1"

var folderOwnerKind = sdk.Kind{
	Schema: sdk.NewSimpleSchema("folder.grafana.app", "v1beta1", &sdk.UntypedObject{}, &sdk.UntypedList{}, sdk.WithKind("Folder"), sdk.WithPlural("folders")),
	Codecs: map[sdk.KindEncoding]sdk.Codec{sdk.KindEncodingJSON: sdk.NewPassthroughJSONCodec()},
}

func makeResourceFolderOwner() *common.Resource {
	return common.NewResource(common.CategoryGrafanaOSS, folderOwnerName, orgResourceIDString("folderUID"), &folderOwnerResource{})
}

type folderOwnerResource struct{ basePluginFrameworkResource }

type folderOwnerOperation int

const (
	ownerCreate folderOwnerOperation = iota
	ownerUpdate
	ownerDelete
)

type folderOwnerModel struct {
	ID        types.String `tfsdk:"id"`
	Namespace types.String `tfsdk:"namespace"`
	FolderUID types.String `tfsdk:"folder_uid"`
	OrgID     types.String `tfsdk:"org_id"`
	TeamUID   types.String `tfsdk:"team_uid"`
}

func (*folderOwnerResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = folderOwnerName
}

func (*folderOwnerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	org := pluginFrameworkOrgIDAttribute()
	org.Validators = []validator.String{folderOwnerOrgValidator{}}
	org.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the owning team of an existing Grafana folder, not its permissions or team membership. Requires the `folder.grafana.app/v1beta1` API and folder storage that persists owner references (legacy storage does not).\n\n" +
			"The folder and team must belong to the same organization or Cloud stack. On self-hosted Grafana, service accounts use their own organization. With basic auth, use the numeric `org_id` for a non-default organization. When switching from a token to basic auth, use that org ID instead of the token's `0` alias; refresh uses the namespace already saved in state.\n\n" +
			"A reassignment writes a unique `terraform.grafana.com/folder-owner-operation` annotation with the owner change. If the response is lost, the provider reads the folder once and only accepts a matching operation and owner. If it cannot confirm the write, verify the live owner before reimporting.\n\n" +
			"Configure only one owner resource per folder. Import existing attachments. If a create fails, check whether Grafana attached the expected team before importing. A `Team` reference from another API group must be resolved first because Grafana's folder header does not distinguish API groups. Reassign the team in place; do not use `create_before_destroy` to replace an attachment on the same folder. Destroying this resource detaches the team last applied or imported, but leaves a team assigned outside Terraform in place. It does not delete the folder or team.",
		Attributes: map[string]schema.Attribute{
			"id":        schema.StringAttribute{Computed: true, Description: "The org-qualified folder UID."},
			"namespace": schema.StringAttribute{Computed: true, Description: "Grafana namespace in which this attachment was created or imported."},
			"org_id":    org,
			"folder_uid": schema.StringAttribute{
				Required:      true,
				Description:   "UID of the folder to manage.",
				Validators:    []validator.String{stringvalidator.RegexMatches(common.UIDRegexp, "must be a folder UID")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"team_uid": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "UID of an existing team in the folder's organization (use `grafana_team.security.team_uid`, not `.id` or `.team_id`). Before attaching or changing the owner, the provider checks that it can read a team with this UID.",
				Validators:          []validator.String{stringvalidator.RegexMatches(common.UIDRegexp, "must be a team UID, not an org-qualified Terraform resource ID")},
			},
		},
	}
}

type folderOwnerOrgValidator struct{}

func (folderOwnerOrgValidator) Description(context.Context) string {
	return "must be a non-negative integer"
}
func (v folderOwnerOrgValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v folderOwnerOrgValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if id, err := strconv.ParseInt(req.ConfigValue.ValueString(), 10, 64); err != nil || id < 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid organization ID", "org_id "+v.Description(ctx)+".")
	}
}

// An org change requires replacement only if these credentials can actually move
// the attachment. Use the refreshed namespace so planning needs no extra API call.
func (r *folderOwnerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var prior, planned folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &planned)...)
	if resp.Diagnostics.HasError() || planned.OrgID.Equal(prior.OrgID) {
		return
	}
	if r.commonClient == nil || r.config == nil {
		resp.Diagnostics.AddError("Cannot plan organization change", "Configure the Grafana provider before changing org_id.")
		return
	}
	ns := prior.Namespace.ValueString()
	if planned.OrgID.IsUnknown() {
		// A token cannot change orgs. Validate its value during Update once known,
		// rather than destroying an attachment for a speculative replacement.
		if r.canSelectOrg(ns) {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("org_id"))
		}
		return
	}
	target := r.targetForOrg(ns, planned, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() && target.Namespace != ns {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("org_id"))
	}
}

func (r *folderOwnerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := orgResourceIDString("folderUID").Split(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid folder owner import ID", err.Error())
		return
	}
	uid := parts[len(parts)-1].(string)
	if !common.UIDRegexp.MatchString(uid) {
		resp.Diagnostics.AddError("Invalid folder UID", "Import by folder UID or orgID:folderUID.")
		return
	}
	data := folderOwnerModel{FolderUID: types.StringValue(uid)}
	if len(parts) == 2 {
		data.OrgID = types.StringValue(strconv.FormatInt(parts[0].(int64), 10))
	}
	cli, target := r.folderClient(ctx, data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	owner, found, err := readFolderOwner(ctx, cli, target.Identifier)
	if err != nil {
		resp.Diagnostics.AddError("Failed to import folder owner", err.Error())
		return
	}
	if !found || owner == "" {
		resp.Diagnostics.AddError("No team owner to import", "The folder must have a team owner with a matching name and UID.")
		return
	}
	data.TeamUID = types.StringValue(owner)
	resp.Diagnostics.Append(setManagedTeamUID(ctx, resp.Private, owner)...)
	if r.config.APIKey != "" {
		// The import qualifier was verified above. Match grafana_folder's token-scoped ID.
		target.orgID = 0
		data.OrgID = types.StringNull()
	}
	target.recordIn(&data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *folderOwnerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, ownerCreate, types.StringNull(), resp.Private)
}

func (r *folderOwnerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var namespace types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("namespace"), &namespace)...)
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, ownerUpdate, namespace, resp.Private)
}

func (r *folderOwnerResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, op folderOwnerOperation, namespace types.String, private privateStateSetter) {
	var data folderOwnerModel
	diags.Append(plan.Get(ctx, &data)...)
	if diags.HasError() {
		return
	}
	data.Namespace = namespace
	cli, target := r.folderClient(ctx, data, diags)
	if diags.HasError() {
		return
	}
	r.reconcile(ctx, cli, target, data.TeamUID.ValueString(), op, diags)
	if diags.HasError() {
		return
	}
	target.recordIn(&data)
	diags.Append(state.Set(ctx, &data)...)
	diags.Append(setManagedTeamUID(ctx, private, data.TeamUID.ValueString())...)
}

func (r *folderOwnerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	managed, diags := getManagedTeamUID(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	// The owner seen by refresh may be stale. Compare the managed UID with
	// the live reference in reconcile, under the resourceVersion precondition.
	if resp.Diagnostics.HasError() || managed == "" {
		return
	}
	r.resolveStoredOrgAlias(&data)
	cli, target := r.folderClient(ctx, data, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		r.reconcile(ctx, cli, target, managed, ownerDelete, &resp.Diagnostics)
	}
}

func getManagedTeamUID(ctx context.Context, private privateStateGetter) (string, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, managedTeamKey)
	if diags.HasError() || raw == nil {
		return "", diags
	}
	var uid string
	if err := json.Unmarshal(raw, &uid); err != nil {
		diags.AddError("Failed to read managed team UID", err.Error())
	}
	return uid, diags
}

func setManagedTeamUID(ctx context.Context, private privateStateSetter, uid string) diag.Diagnostics {
	raw, err := json.Marshal(uid)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Failed to encode managed team UID", err.Error())
		return diags
	}
	return private.SetKey(ctx, managedTeamKey, raw)
}

type folderOwnerTarget struct {
	sdk.Identifier
	orgID int64
}

func (t folderOwnerTarget) recordIn(data *folderOwnerModel) {
	data.Namespace = types.StringValue(t.Namespace)
	data.ID = types.StringValue(MakeOrgResourceID(t.orgID, t.Name))
	if data.OrgID.IsNull() || data.OrgID.IsUnknown() {
		data.OrgID = types.StringValue(strconv.FormatInt(t.orgID, 10))
	}
}

func (r *folderOwnerResource) canSelectOrg(ns string) bool {
	return r.commonClient != nil && r.commonClient.CanOverrideOrg && !strings.HasPrefix(ns, "stacks-")
}

func (r *folderOwnerResource) targetForOrg(ns string, data folderOwnerModel, diags *diag.Diagnostics) folderOwnerTarget {
	id := sdk.Identifier{Namespace: ns, Name: data.FolderUID.ValueString()}
	// Match grafana_folder and grafana_team: the legacy client's effective org
	// defaults to 1 for basic auth and 0 for an org-scoped token. It is not
	// necessarily the org_id configured on the App Platform transport.
	orgID := r.config.OrgID
	if !data.OrgID.IsNull() && !data.OrgID.IsUnknown() {
		var err error
		orgID, err = strconv.ParseInt(data.OrgID.ValueString(), 10, 64)
		if err != nil || orgID < 0 || (orgID == 0 && r.config.OrgID != 0) {
			diags.AddAttributeError(path.Root("org_id"), "Invalid organization ID", "Provide a positive organization ID, or omit org_id to use the folder's default organization.")
			return folderOwnerTarget{}
		}
	}
	if orgID > 0 {
		target := claims.OrgNamespaceFormatter(orgID)
		switch {
		case r.canSelectOrg(ns):
			id.Namespace = target
		case orgID != r.config.OrgID && target != ns:
			diags.AddAttributeError(path.Root("org_id"), "Cannot override organization", "Targeting a different organization requires basic authentication on self-hosted Grafana.")
			return folderOwnerTarget{}
		}
	}
	return folderOwnerTarget{Identifier: id, orgID: orgID}
}

// A token records org_id=0 and the actual namespace. After switching to
// self-hosted basic auth, resolve that alias from state, never from the new
// credential's default org. New configuration still goes through targetForOrg.
func (r *folderOwnerResource) resolveStoredOrgAlias(data *folderOwnerModel) {
	ns := data.Namespace.ValueString()
	id, err := strconv.ParseInt(data.OrgID.ValueString(), 10, 64)
	if err != nil || id != 0 || !r.canSelectOrg(ns) {
		return
	}
	if info, err := claims.ParseNamespace(ns); err == nil && info.OrgID > 0 && claims.OrgNamespaceFormatter(info.OrgID) == ns {
		data.OrgID = types.StringValue(strconv.FormatInt(info.OrgID, 10))
	}
}

func (r *folderOwnerResource) folderClient(ctx context.Context, data folderOwnerModel, diags *diag.Diagnostics) (sdk.Client, folderOwnerTarget) {
	ns, nsDiags := r.commonClient.AppPlatformNamespaceWithOrg(ctx, r.selfHostedOrg)
	diags.Append(nsDiags...)
	if diags.HasError() {
		return nil, folderOwnerTarget{}
	}
	target := r.targetForOrg(ns, data, diags)
	if diags.HasError() {
		return nil, target
	}
	if saved := data.Namespace.ValueString(); saved != "" && saved != target.Namespace {
		diags.AddError("Folder owner namespace changed", fmt.Sprintf("This attachment belongs to %q, but the provider now targets %q. Use credentials for the original namespace.", saved, target.Namespace))
		return nil, target
	}
	cli, err := r.commonClient.GrafanaAppPlatformAPI.ClientFor(folderOwnerKind)
	if err != nil {
		diags.AddError("Failed to configure folder client", err.Error())
	}
	return cli, target
}

// Called only after stack discovery, so Cloud tokens need not read /api/user.
func (r *folderOwnerResource) selfHostedOrg(ctx context.Context) (int64, error) {
	if r.config.APIKey == "" {
		if r.config.OrgID > 0 {
			return r.config.OrgID, nil
		}
		return r.commonClient.GrafanaOrgID, nil
	}
	user, err := r.client.SignedInUser.GetSignedInUserWithParams(signed_in_user.NewGetSignedInUserParams().WithContext(ctx))
	if err != nil {
		return 0, fmt.Errorf("reading token organization from /api/user: %w", err)
	}
	if user.Payload == nil || user.Payload.OrgID <= 0 {
		return 0, fmt.Errorf("/api/user did not return a valid organization ID")
	}
	return user.Payload.OrgID, nil
}

func (r *folderOwnerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.resolveStoredOrgAlias(&data)
	cli, target := r.folderClient(ctx, data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	uid, found, err := readFolderOwner(ctx, cli, target.Identifier)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read folder owner", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	target.recordIn(&data)
	data.TeamUID = types.StringNull()
	if uid != "" {
		data.TeamUID = types.StringValue(uid)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func readFolderOwner(ctx context.Context, cli sdk.Client, id sdk.Identifier) (uid string, found bool, err error) {
	folder, err := cli.Get(ctx, id)
	if apierrors.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	refs := folder.GetOwnerReferences()
	i, err := teamOwnerIndex(refs)
	if err != nil || i < 0 {
		return "", false, err
	}
	return storedTeamUID(refs[i]), true, nil
}

func (r *folderOwnerResource) reconcile(ctx context.Context, cli sdk.Client, target folderOwnerTarget, teamUID string, op folderOwnerOperation, diags *diag.Diagnostics) {
	detach := op == ownerDelete
	id := target.Identifier
	folder, err := cli.Get(ctx, id)
	if detach && apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		diags.AddError("Failed to read folder for owner update", err.Error())
		return
	}
	patch, err := folderOwnerPatch(folder, teamUID, op)
	if err != nil {
		diags.AddError("Failed to update folder owner", err.Error())
		return
	}
	if len(patch.Operations) == 0 {
		return
	}
	if !detach {
		if err := r.verifyOwnerTeam(ctx, target, teamUID); err != nil {
			diags.AddAttributeError(path.Root("team_uid"), "Cannot verify folder owner team", err.Error())
			return
		}
	}
	updated, err := patchFolderOwnership(ctx, cli, id, folder, patch, op)
	if detach && apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		diags.AddError("Failed to patch folder owner", err.Error())
		return
	}
	// Don't report success if the server ignored the owner change.
	i, err := teamOwnerIndex(updated.GetOwnerReferences())
	if err != nil {
		diags.AddError("Failed to verify folder owner", err.Error())
		return
	}
	if (detach && i >= 0) || (!detach && (i < 0 || storedTeamUID(updated.GetOwnerReferences()[i]) != teamUID)) {
		diags.AddError("Folder owner was not updated", fmt.Sprintf("Folder %q did not return the requested owner change. Check that the instance supports team-owned folders.", id.Name))
	}
}

// Reassignments carry a fresh receipt in the same version-guarded PATCH as the
// owner. If the response is lost, the owner alone cannot distinguish our write
// from someone else assigning the same team. Never replay the PATCH.
func patchFolderOwnership(ctx context.Context, cli sdk.Client, id sdk.Identifier, folder metav1.Object, patch sdk.PatchRequest, op folderOwnerOperation) (sdk.Object, error) {
	annotations := folder.GetAnnotations()
	path := "/metadata/annotations/" + strings.ReplaceAll(ownerOperationAnnotation, "/", "~1")
	if op != ownerUpdate {
		if _, ok := annotations[ownerOperationAnnotation]; op == ownerDelete && ok {
			patch.Operations = append(patch.Operations, sdk.PatchOperation{Operation: sdk.PatchOpRemove, Path: path})
		}
		return cli.Patch(ctx, id, patch, sdk.PatchOptions{})
	}

	receipt := uuid.NewString()
	change := sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path, Value: receipt}
	if len(annotations) == 0 {
		change.Path = "/metadata/annotations"
		change.Value = map[string]string{ownerOperationAnnotation: receipt}
	}
	body, err := json.Marshal(append(patch.Operations, change))
	if err != nil {
		return nil, err
	}
	// SDK PatchOptions cannot disable client-go's Retry-After replay. Use the
	// same authenticated REST client, but set the retry limit on this request.
	client, ok := cli.(interface{ RESTClient() rest.Interface })
	if !ok {
		return nil, fmt.Errorf("folder client does not expose a Kubernetes REST client")
	}
	updated := folderOwnerKind.ZeroValue()
	err = client.RESTClient().Patch(ktypes.JSONPatchType).Namespace(id.Namespace).
		Resource(folderOwnerKind.Resource()).Name(id.Name).Body(body).MaxRetries(0).Do(ctx).Into(updated)
	if err == nil || ctx.Err() != nil {
		return updated, err
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		if code := status.Status().Code; code >= http.StatusBadRequest && code < http.StatusInternalServerError && code != http.StatusRequestTimeout {
			return nil, err
		}
	}
	observed, readErr := cli.Get(ctx, id)
	if readErr == nil && observed.GetAnnotations()[ownerOperationAnnotation] == receipt {
		return observed, nil // reconcile still verifies both owner fields before recording the new team
	}
	return nil, fmt.Errorf("%w; could not confirm the reassignment. Verify the folder owner before reimporting the attachment", err)
}

// Older Grafana versions with team folders do not necessarily serve the IAM Team
// endpoint. Their /api/teams/{id} also takes a numeric ID, not a UID. Search the
// effective folder org and compare UIDs exactly, never team IDs or display names.
func (r *folderOwnerResource) verifyOwnerTeam(ctx context.Context, target folderOwnerTarget, want string) error {
	client, _, err := r.clientFromNewOrgResource(strconv.FormatInt(target.orgID, 10))
	if err != nil {
		return err
	}
	namespace := target.Namespace
	var seen int64
	for page := int64(1); ; page++ {
		params := teams.NewSearchTeamsParams().WithContext(ctx).WithPage(&page)
		resp, err := client.Teams.SearchTeams(params)
		if err != nil {
			return fmt.Errorf("could not read teams in namespace %q; ownership was not changed: %w", namespace, err)
		}
		for _, team := range resp.Payload.Teams {
			if team == nil || team.UID == nil || *team.UID != want {
				continue
			}
			// Cloud credentials are stack-scoped. On self-hosted Grafana,
			// verify the returned org matches the folder namespace as well.
			if strings.HasPrefix(namespace, "stacks-") || (team.OrgID != nil && claims.OrgNamespaceFormatter(*team.OrgID) == namespace) {
				return nil
			}
		}
		seen += int64(len(resp.Payload.Teams))
		if len(resp.Payload.Teams) == 0 || seen >= resp.Payload.TotalCount {
			return fmt.Errorf("no visible team with UID %q in namespace %q; ownership was not changed. Check the team UID and team-read permissions", want, namespace)
		}
	}
}

// Grafana's folder header picks the first Team regardless of API group.
// Refuse ambiguous Team owners while leaving unrelated kinds alone.
func teamOwnerIndex(refs []metav1.OwnerReference) (int, error) {
	index := -1
	for i, ref := range refs {
		if ref.Kind != "Team" {
			continue
		}
		if !strings.HasPrefix(ref.APIVersion, "iam.grafana.app/") {
			return -1, fmt.Errorf("folder has a Team owner reference from %q; resolve the conflicting reference before managing the folder owner", ref.APIVersion)
		}
		if index >= 0 {
			return -1, fmt.Errorf("folder has multiple IAM Team owner references; select a single owner before managing it with Terraform")
		}
		index = i
	}
	return index, nil
}

// There is no single owning team when the header (uid) and search index (name) disagree.
func storedTeamUID(ref metav1.OwnerReference) string {
	if ref.Name != string(ref.UID) {
		return ""
	}
	return ref.Name
}

func folderOwnerPatch(folder metav1.Object, teamUID string, op folderOwnerOperation) (sdk.PatchRequest, error) {
	refs := folder.GetOwnerReferences()
	i, err := teamOwnerIndex(refs)
	if err != nil {
		return sdk.PatchRequest{}, err
	}
	if op == ownerCreate && i >= 0 {
		return sdk.PatchRequest{}, fmt.Errorf("folder %q already has a team owner. Import the attachment to manage it, or use destroy-before-create when forcing replacement on the same folder", folder.GetName())
	}
	const path = "/metadata/ownerReferences"
	var change sdk.PatchOperation
	switch {
	case op == ownerDelete:
		if i < 0 || storedTeamUID(refs[i]) != teamUID {
			return sdk.PatchRequest{}, nil
		}
		change = sdk.PatchOperation{Operation: sdk.PatchOpRemove, Path: fmt.Sprintf("%s/%d", path, i)}
	case i >= 0:
		if storedTeamUID(refs[i]) == teamUID {
			return sdk.PatchRequest{}, nil
		}
		ref := refs[i] // preserve controller and blockOwnerDeletion flags
		ref.Name, ref.UID = teamUID, ktypes.UID(teamUID)
		change = sdk.PatchOperation{Operation: sdk.PatchOpReplace, Path: fmt.Sprintf("%s/%d", path, i), Value: ref}
	default:
		ref := metav1.OwnerReference{APIVersion: teamOwnerAPIVersion, Kind: "Team", Name: teamUID, UID: ktypes.UID(teamUID)}
		if len(refs) == 0 {
			change = sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path, Value: []metav1.OwnerReference{ref}}
		} else {
			change = sdk.PatchOperation{Operation: sdk.PatchOpAdd, Path: path + "/-", Value: ref}
		}
	}
	return sdk.PatchRequest{Operations: []sdk.PatchOperation{
		{Operation: sdk.PatchOpTest, Path: "/metadata/resourceVersion", Value: folder.GetResourceVersion()}, change,
	}}, nil
}
