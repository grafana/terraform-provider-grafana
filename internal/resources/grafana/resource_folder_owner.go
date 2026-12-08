package grafana

import (
	"context"
	"fmt"
	"strconv"
	"strings"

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
)

const folderOwnerName = "grafana_folder_owner"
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
	org.PlanModifiers = []planmodifier.String{&orgIDAttributePlanModifier{}, stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			// Zero denotes the token's own org. Validate this change in place rather
			// than detaching the owner just to switch between equivalent IDs.
			resp.RequiresReplace = req.StateValue.ValueString() != "0" && req.PlanValue.ValueString() != "0"
		}, "Replace when changing organizations.", "Replace when changing organizations.")}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the owning team of an existing Grafana folder, not its permissions or team membership. Requires the `folder.grafana.app/v1beta1` API and folder storage that persists owner references (legacy storage does not).\n\n" +
			"The folder and team must belong to the same organization or Cloud stack. On self-hosted Grafana, service accounts use their own organization. With basic auth, set `org_id` to the folder's `org_id` when managing a non-default organization.\n\n" +
			"Configure only one owner resource per folder. Import existing attachments. If a create fails, check whether Grafana attached the expected team before importing. A `Team` reference from another API group must be resolved first because Grafana's folder header does not distinguish API groups. Reassign the team in place; do not use `create_before_destroy` to replace an attachment on the same folder. Destroying this resource detaches the team; it does not delete the folder or team.",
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
	r.folderClient(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.config.APIKey != "" {
		// The import qualifier was verified above. Match grafana_folder's token-scoped ID.
		data.OrgID = types.StringValue("0")
		data.ID = types.StringValue(MakeOrgResourceID(0, uid))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *folderOwnerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, ownerCreate, types.StringNull())
}

func (r *folderOwnerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var namespace types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("namespace"), &namespace)...)
	r.apply(ctx, req.Plan, &resp.State, &resp.Diagnostics, ownerUpdate, namespace)
}

func (r *folderOwnerResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, op folderOwnerOperation, namespace types.String) {
	var data folderOwnerModel
	diags.Append(plan.Get(ctx, &data)...)
	if diags.HasError() {
		return
	}
	data.Namespace = namespace
	r.reconcile(ctx, &data, op, diags)
	if diags.HasError() {
		return
	}
	diags.Append(state.Set(ctx, &data)...)
}

func (r *folderOwnerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if !resp.Diagnostics.HasError() {
		r.reconcile(ctx, &data, ownerDelete, &resp.Diagnostics)
	}
}

func (r *folderOwnerResource) folderClient(ctx context.Context, data *folderOwnerModel, diags *diag.Diagnostics) (sdk.Client, sdk.Identifier) {
	ns, nsDiags := r.commonClient.AppPlatformNamespace(ctx)
	diags.Append(nsDiags...)
	id := sdk.Identifier{Namespace: ns, Name: data.FolderUID.ValueString()}
	if diags.HasError() {
		return nil, id
	}
	if r.config.APIKey != "" && !strings.HasPrefix(ns, "stacks-") {
		// The legacy token client has no automatic X-Grafana-Org-Id header.
		// Ask for the token's actual org, not the provider schema's default (1).
		user, err := r.client.SignedInUser.GetSignedInUserWithParams(signed_in_user.NewGetSignedInUserParams().WithContext(ctx))
		if err != nil {
			diags.AddError("Cannot determine folder owner namespace", fmt.Sprintf("Reading the service account's organization from /api/user: %s", err))
			return nil, id
		}
		if user.Payload == nil || user.Payload.OrgID <= 0 {
			diags.AddError("Cannot determine folder owner namespace", "/api/user did not return a valid organization ID for the service account.")
			return nil, id
		}
		ns = claims.OrgNamespaceFormatter(user.Payload.OrgID)
		id.Namespace = ns
	}
	// Match grafana_folder and grafana_team: the legacy client's effective org
	// defaults to 1 for basic auth and 0 for an org-scoped token. It is not
	// necessarily the org_id configured on the App Platform transport.
	orgID := r.config.OrgID
	if !data.OrgID.IsNull() && !data.OrgID.IsUnknown() {
		var err error
		orgID, err = strconv.ParseInt(data.OrgID.ValueString(), 10, 64)
		if err != nil || orgID < 0 || (orgID == 0 && r.config.OrgID != 0) {
			diags.AddAttributeError(path.Root("org_id"), "Invalid organization ID", "Provide a positive organization ID, or omit org_id to use the folder's default organization.")
			return nil, id
		}
	} else {
		data.OrgID = types.StringValue(strconv.FormatInt(orgID, 10))
	}
	if orgID > 0 {
		target := claims.OrgNamespaceFormatter(orgID)
		switch {
		case r.commonClient.CanOverrideOrg && !strings.HasPrefix(ns, "stacks-"):
			id.Namespace = target
		case orgID != r.config.OrgID && target != ns:
			diags.AddAttributeError(path.Root("org_id"), "Cannot override organization", "Targeting a different organization requires basic authentication on self-hosted Grafana.")
			return nil, id
		}
	}
	if saved := data.Namespace.ValueString(); saved != "" && saved != id.Namespace {
		diags.AddError("Folder owner namespace changed", fmt.Sprintf("This attachment belongs to %q, but the provider now targets %q. Use credentials for the original namespace.", saved, id.Namespace))
		return nil, id
	}
	data.Namespace = types.StringValue(id.Namespace)
	data.ID = types.StringValue(MakeOrgResourceID(orgID, id.Name))
	cli, err := r.commonClient.GrafanaAppPlatformAPI.ClientFor(folderOwnerKind)
	if err != nil {
		diags.AddError("Failed to configure folder client", err.Error())
	}
	return cli, id
}

func (r *folderOwnerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data folderOwnerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cli, id := r.folderClient(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	folder, err := cli.Get(ctx, id)
	if apierrors.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Failed to read folder owner", err.Error())
		return
	}
	i, err := teamOwnerIndex(folder.GetOwnerReferences())
	if err != nil {
		resp.Diagnostics.AddError("Failed to read folder owner", err.Error())
		return
	}
	if i < 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	data.TeamUID = types.StringNull()
	if uid := storedTeamUID(folder.GetOwnerReferences()[i]); uid != "" {
		data.TeamUID = types.StringValue(uid)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *folderOwnerResource) reconcile(ctx context.Context, data *folderOwnerModel, op folderOwnerOperation, diags *diag.Diagnostics) {
	detach := op == ownerDelete
	cli, id := r.folderClient(ctx, data, diags)
	if diags.HasError() {
		return
	}
	folder, err := cli.Get(ctx, id)
	if detach && apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		diags.AddError("Failed to read folder for owner update", err.Error())
		return
	}
	patch, err := folderOwnerPatch(folder, data.TeamUID.ValueString(), op)
	if err != nil {
		diags.AddError("Failed to update folder owner", err.Error())
		return
	}
	if len(patch.Operations) == 0 {
		return
	}
	if !detach {
		if err := r.verifyOwnerTeam(ctx, data, id.Namespace); err != nil {
			diags.AddAttributeError(path.Root("team_uid"), "Cannot verify folder owner team", err.Error())
			return
		}
	}
	updated, err := cli.Patch(ctx, id, patch, sdk.PatchOptions{})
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
	if (detach && i >= 0) || (!detach && (i < 0 || storedTeamUID(updated.GetOwnerReferences()[i]) != data.TeamUID.ValueString())) {
		diags.AddError("Folder owner was not updated", fmt.Sprintf("Folder %q did not return the requested owner change. Check that the instance supports team-owned folders.", id.Name))
	}
}

// Older Grafana versions with team folders do not necessarily serve the IAM Team
// endpoint. Their /api/teams/{id} also takes a numeric ID, not a UID. Search the
// effective folder org and compare UIDs exactly, never team IDs or display names.
func (r *folderOwnerResource) verifyOwnerTeam(ctx context.Context, data *folderOwnerModel, namespace string) error {
	client, _, err := r.clientFromNewOrgResource(data.OrgID.ValueString())
	if err != nil {
		return err
	}
	want := data.TeamUID.ValueString()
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
